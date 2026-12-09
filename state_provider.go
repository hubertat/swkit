package swkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/hubertat/swkit/app"
	"github.com/hubertat/swkit/drivers"
)

// maxIoNamesFileSize caps the size of a file LoadIoNames will read. Import is
// reachable over SSH via the TUI's IO-name import prompt, so the read must
// reject huge or endlessly-growing input rather than exhaust memory; 1 MB is
// generously large for a names file (JSON records of driver/type/index/name).
const maxIoNamesFileSize = 1 << 20 // 1 MB

// SwKitProvider implements app.StateProvider for SwKit
type SwKitProvider struct {
	mu      sync.RWMutex
	sw      *SwKit
	namesMu sync.RWMutex
	names   map[string]string

	// hookResolved, when set (tests only), runs in GetState and
	// PreviewSchedule right after the SwKit was resolved and p.mu released.
	hookResolved func()
	// hookPreviewSlot, when set (tests only), runs in PreviewSchedule while
	// it holds a forecast slot, before the forecast.
	hookPreviewSlot func()

	// The preview's work budget (see PreviewSchedule): at most
	// previewSlots forecasts run at once, and draft sites share a small
	// bounded set of resolvers (with their sun caches).
	previewOnce   sync.Once
	previewSem    chan struct{}
	previewMu     sync.Mutex
	previewDrafts []previewDraft // oldest first, at most previewDraftCap
}

// previewDraft is a resolver for one draft site, kept across requests.
type previewDraft struct {
	loc      *time.Location
	lat, lon float64
	res      scheduleResolver
}

const (
	// previewSlots bounds concurrent preview forecasts. A cold sun
	// forecast at a polar site can compute a year of crossings; the
	// endpoint is unauthenticated, so requests beyond this wait.
	previewSlots = 2
	// previewDraftCap bounds the draft-site resolvers kept for reuse.
	previewDraftCap = 4
)

// previewSlotWait is how long a preview waits for a forecast slot before
// it gives up with app.ErrSchedulePreviewBusy (a var for tests).
var previewSlotWait = 2 * time.Second

// NewStateProvider creates a new state provider for the given SwKit instance
func NewStateProvider(sw *SwKit) *SwKitProvider {
	return &SwKitProvider{sw: sw, names: make(map[string]string)}
}

// Reload atomically swaps the underlying SwKit instance.
// Called during config hot-reload after the new SwKit is set up.
func (p *SwKitProvider) Reload(newSk *SwKit) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sw = newSk
}

// SetIoName sets or deletes (when name is empty) a custom name for the given key.
func (p *SwKitProvider) SetIoName(key, name string) {
	p.namesMu.Lock()
	defer p.namesMu.Unlock()
	if name == "" {
		delete(p.names, key)
	} else {
		p.names[key] = name
	}
}

// GetIoName returns the custom name for a single IO key.
func (p *SwKitProvider) GetIoName(key string) string {
	p.namesMu.RLock()
	defer p.namesMu.RUnlock()
	return p.names[key]
}

// GetIoNames returns a copy of all custom names.
func (p *SwKitProvider) GetIoNames() map[string]string {
	p.namesMu.RLock()
	defer p.namesMu.RUnlock()
	cp := make(map[string]string, len(p.names))
	for k, v := range p.names {
		cp[k] = v
	}
	return cp
}

// LoadIoNames reads a JSON file of named IO points and populates the names map.
// Only regular files up to maxIoNamesFileSize are accepted: this rejects
// FIFOs and other special files that could block the read forever, and bounds
// memory use even if the file grows between the stat and the read.
func (p *SwKitProvider) LoadIoNames(path string) error {
	// Stat the path (not an opened handle) before opening it: opening a FIFO
	// for read blocks until a writer connects, so the regular-file check must
	// happen first or this call inherits exactly the hang it's meant to
	// reject. There is a narrow TOCTOU window if path is replaced with a
	// special file between this stat and the Open below; that is accepted
	// (no sandboxing/allowlist is in scope here), same as any other stat-then-open.
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat io names file %q: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("io names file %q is not a regular file (mode %s)", path, info.Mode())
	}
	if info.Size() > maxIoNamesFileSize {
		return fmt.Errorf("io names file %q is %d bytes, exceeds %d byte limit", path, info.Size(), maxIoNamesFileSize)
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open io names file %q: %w", path, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxIoNamesFileSize+1))
	if err != nil {
		return fmt.Errorf("read io names file %q: %w", path, err)
	}
	if len(data) > maxIoNamesFileSize {
		return fmt.Errorf("io names file %q exceeds %d byte limit", path, maxIoNamesFileSize)
	}

	type entry struct {
		Driver string `json:"driver"`
		Type   string `json:"type"`
		Index  int    `json:"index"`
		Name   string `json:"name"`
	}
	var entries []entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("parse io names file %q: %w", path, err)
	}
	p.namesMu.Lock()
	defer p.namesMu.Unlock()
	for _, e := range entries {
		if e.Name != "" {
			key := app.IoDebugKey(e.Driver, e.Type, e.Index)
			p.names[key] = e.Name
		}
	}
	return nil
}

// SaveIoNames writes all named IO points to a JSON file.
// It reads current state to populate the hw_name field.
func (p *SwKitProvider) SaveIoNames(path string) error {
	state := p.GetState()

	// Build a map from key → hw_name
	hwNames := make(map[string]string, len(state.IoDebug))
	for _, pt := range state.IoDebug {
		key := app.IoDebugKey(pt.DriverName, pt.Type, pt.Index)
		hwNames[key] = pt.Name
	}

	type entry struct {
		Driver string `json:"driver"`
		Type   string `json:"type"`
		Index  int    `json:"index"`
		HwName string `json:"hw_name"`
		Name   string `json:"name"`
	}

	names := p.GetIoNames()
	entries := make([]entry, 0, len(names))
	for key, name := range names {
		// Parse key back: "driver|type|index"
		// Find points from state that match this key
		for _, pt := range state.IoDebug {
			if app.IoDebugKey(pt.DriverName, pt.Type, pt.Index) == key {
				entries = append(entries, entry{
					Driver: pt.DriverName,
					Type:   pt.Type,
					Index:  pt.Index,
					HwName: hwNames[key],
					Name:   name,
				})
				break
			}
		}
	}

	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// GetState returns the current application state snapshot.
//
// It only holds p.mu for long enough to read the current *SwKit pointer; the
// rest of the snapshot is built against that local copy without the lock
// held. Reload swaps the pointer under p.mu.Lock(), so a GetState already in
// flight simply finishes building its snapshot against the SwKit instance it
// started with. That is correct snapshot semantics (the caller gets a
// consistent view of "some" recent state) and, critically, it means a driver
// call blocking inside GetState no longer holds p.mu and cannot stall Reload
// or a concurrent GetState.
func (p *SwKitProvider) GetState() app.AppState {
	p.mu.RLock()
	sw := p.sw
	p.mu.RUnlock()
	if p.hookResolved != nil {
		p.hookResolved()
	}

	state := app.AppState{
		Name:           sw.Name,
		Timestamp:      time.Now(),
		AutoOffRunning: sw.autoOff.Enabled(),
		// The scheduler is this generation's: a read during a reload sees
		// one generation throughout.
		ScheduleStatus:       sw.SchedulerStatus(),
		ScheduleForecastOnly: !sw.schedulerEnabled,
	}

	// Collect driver states in stable alphabetical order
	driverNames := make([]string, 0, len(sw.ioDrivers))
	for name := range sw.ioDrivers {
		driverNames = append(driverNames, name)
	}
	sort.Strings(driverNames)
	for _, name := range driverNames {
		driver := sw.ioDrivers[name]
		ds := app.DriverState{
			Name:  name,
			Ready: driver.IsReady(),
		}

		// Get status info if available
		if statusProvider, ok := driver.(DriverStatusProvider); ok {
			ds.StatusInfo = statusProvider.Status()
		}

		// Get structured details if available
		if detailProvider, ok := driver.(DriverDetailProvider); ok {
			if d := detailProvider.DriverDetails(); d != nil {
				if b, err := json.Marshal(d); err == nil {
					ds.Details = json.RawMessage(b)
				}
			}
		}

		state.Drivers = append(state.Drivers, ds)
	}

	// Collect device states
	for _, light := range sw.lights {
		ds := p.buildLightState(light)
		state.Devices = append(state.Devices, ds)
	}

	for _, colorLight := range sw.colorLights {
		ds := p.buildColorLightState(colorLight)
		state.Devices = append(state.Devices, ds)
	}

	for _, dimmableLight := range sw.dimmableLights {
		ds := p.buildDimmableLightState(dimmableLight)
		state.Devices = append(state.Devices, ds)
	}

	for _, outlet := range sw.outlets {
		ds := p.buildOutletState(outlet)
		state.Devices = append(state.Devices, ds)
	}

	for _, button := range sw.buttons {
		ds := p.buildButtonState(button)
		state.Devices = append(state.Devices, ds)
	}

	for _, scene := range sw.scenes {
		ds := p.buildSceneState(scene)
		fillSceneSchedule(&ds, sw, scene)
		state.Devices = append(state.Devices, ds)
	}

	// Collect IO debug data from drivers that support it (typed fields for stable order)
	collectIoDebug := func(driverName string, provider drivers.IoDebugProvider) {
		snapshot := provider.GetIoDebugSnapshot()
		for _, pt := range snapshot.Points {
			ioType := "input"
			switch pt.Type {
			case drivers.IoTypeDigitalOutput:
				ioType = "output"
			case drivers.IoTypeAnalogOutput:
				ioType = "analog_output"
			}
			state.IoDebug = append(state.IoDebug, app.IoPointDebugState{
				DriverName:  driverName,
				Index:       pt.Index,
				Name:        pt.Name,
				Type:        ioType,
				State:       pt.State,
				Healthy:     pt.Healthy,
				LastChanged: pt.LastChanged,
				LastEvent:   pt.LastEvent,
				Value:       pt.Value,
				Min:         pt.Min,
				Max:         pt.Max,
			})
		}
	}
	if sw.Wago != nil {
		collectIoDebug(sw.Wago.String(), sw.Wago)
	}
	if sw.Shelly != nil {
		collectIoDebug(sw.Shelly.String(), sw.Shelly)
	}

	// Build IO id → device name map for annotating IO debug points
	ioDeviceMap := make(map[string]string)
	for _, ds := range state.Devices {
		if ds.OutputIoId != "" {
			ioDeviceMap[ds.OutputIoId] = ds.Name
		}
		if ds.RgbwIoId != "" {
			ioDeviceMap[ds.RgbwIoId] = ds.Name
		}
		if ds.AnalogIoId != "" {
			ioDeviceMap[ds.AnalogIoId] = ds.Name
		}
		if ds.EventInputId != "" {
			ioDeviceMap[ds.EventInputId] = ds.Name
		}
	}
	// Annotate each IO point with the device that uses it (if any)
	for i, pt := range state.IoDebug {
		ioTypeStr := "d_in"
		switch pt.Type {
		case "output":
			ioTypeStr = "d_out"
		case "analog_output":
			ioTypeStr = "a_out"
		}
		ioId := fmt.Sprintf("%s|%s|%d", pt.DriverName, ioTypeStr, pt.Index)
		if deviceName, ok := ioDeviceMap[ioId]; ok {
			state.IoDebug[i].ConfiguredAs = deviceName
		}
	}

	// Apply custom names
	ioNames := p.GetIoNames()
	for i, pt := range state.IoDebug {
		key := app.IoDebugKey(pt.DriverName, pt.Type, pt.Index)
		state.IoDebug[i].CustomName = ioNames[key]
	}

	// Collect HomeKit state
	state.HomeKit = app.HomeKitState{
		Enabled:     len(sw.HkPin) == 8,
		Pin:         sw.HkPin,
		Address:     sw.HkAddress,
		DeviceCount: len(sw.getHkThings()),
	}

	return state
}

// Subscribe returns a channel that receives state updates at the specified interval.
// The channel is buffered (size 1): periodic sends are non-blocking so a slow consumer
// never stalls the ticker goroutine.
// runGetState runs GetState on its own goroutine and reports the result on a
// dedicated, single-use buffered channel (capacity 1). A dedicated channel per
// call is required, not just convenient: if GetState is blocked inside a
// driver call when the caller gives up on it (context cancelled, or a fresh
// call started because the previous one is still stuck), the abandoned
// goroutine must still be able to send its eventual result without anyone
// listening or panicking. Sharing the subscriber's own channel would risk a
// send on it after Subscribe's goroutine has returned and closed it.
func (p *SwKitProvider) runGetState() <-chan app.AppState {
	result := make(chan app.AppState, 1)
	go func() {
		result <- p.GetState()
	}()
	return result
}

// Subscribe returns a channel that receives state updates at the specified interval.
// The channel is buffered (size 1): periodic sends are non-blocking so a slow consumer
// never stalls the ticker goroutine.
//
// GetState reads driver state and can block indefinitely if a driver's
// call hangs (e.g. a wedged Shelly/MQTT round trip). Every GetState call is
// therefore run on its own goroutine, and the subscriber selects on its
// result versus ctx.Done() so that cancellation always wins immediately,
// even mid-poll. Only one GetState call is allowed in flight at a time: while
// one is still running, ticks are skipped rather than spawning another
// goroutine, so a stuck driver cannot accumulate goroutines at the ticker's
// rate. A goroutine stuck inside a blocked driver call is leaked until that
// call returns (Go cannot interrupt it), but it can only ever write to its
// own dedicated result channel, never to ch, so it cannot panic on a closed
// channel or corrupt a later subscription.
func (p *SwKitProvider) Subscribe(ctx context.Context, interval time.Duration) <-chan app.AppState {
	ch := make(chan app.AppState, 1)

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		defer close(ch)

		// Initial fetch: run off-goroutine so cancellation can win the race
		// even if this very first GetState blocks in a driver call.
		pending := p.runGetState()

		for {
			select {
			case state := <-pending:
				select {
				case ch <- state:
				default:
				}
				pending = nil
			case <-ticker.C:
				if pending == nil {
					pending = p.runGetState()
				}
				// else: previous GetState still running, skip this tick.
			case <-ctx.Done():
				return
			}
		}
	}()

	return ch
}

func (p *SwKitProvider) buildLightState(light *Light) app.DeviceState {
	isOn := false
	isHealthy := true
	stateErr := ""
	outputIoId := ""

	if light.output != nil {
		if state, err := light.output.GetState(); err == nil {
			isOn = state
		} else {
			stateErr = err.Error()
		}
		isHealthy = isOutputHealthy(light.output)
		outputIoId = light.output.String()
	}

	ds := app.DeviceState{
		Name:           light.name,
		Type:           app.DeviceTypeLight,
		IsOn:           isOn,
		IsHealthy:      isHealthy,
		IsFaulty:       light.isFaulty.Load(),
		HomeKitEnabled: !light.disableHomekit,
		StateError:     stateErr,
		OutputIoId:     outputIoId,
	}
	fillAutoOffState(&ds, light.autoOff, light)
	return ds
}

func (p *SwKitProvider) buildColorLightState(cl *ColorLight) app.DeviceState {
	isOn := false
	isHealthy := true
	stateErr := ""
	outputIoId := ""
	rgbwIoId := ""

	if cl.onDigitalOut != nil {
		if state, err := cl.onDigitalOut.GetState(); err == nil {
			isOn = state
		} else {
			stateErr = err.Error()
		}
		isHealthy = isOutputHealthy(cl.onDigitalOut)
		outputIoId = cl.onDigitalOut.String()
	}

	if cl.rgbwOut != nil {
		rgbwIoId = cl.rgbwOut.String()
	}

	ds := app.DeviceState{
		Name:           cl.name,
		Type:           app.DeviceTypeColorLight,
		IsOn:           isOn,
		IsHealthy:      isHealthy,
		IsFaulty:       cl.isFaulty.Load(),
		HomeKitEnabled: !cl.disableHomekit,
		StateError:     stateErr,
		OutputIoId:     outputIoId,
		RgbwIoId:       rgbwIoId,
	}
	fillAutoOffState(&ds, cl.autoOff, cl)
	return ds
}

func (p *SwKitProvider) buildDimmableLightState(dl *DimmableLight) app.DeviceState {
	isOn := false
	isHealthy := true
	stateErr := ""
	outputIoId := ""
	analogIoId := ""
	brightness := 0

	// The digital output is optional; without it on/off is derived from the
	// analog output (DimmableLight.GetState) and health comes from it too.
	if dl.onOut != nil {
		if state, err := dl.onOut.GetState(); err == nil {
			isOn = state
		} else {
			stateErr = err.Error()
		}
		isHealthy = isOutputHealthy(dl.onOut)
		outputIoId = dl.onOut.String()
	}

	if dl.briOut != nil {
		analogIoId = dl.briOut.String()
		// Raw readback on purpose, not dl.readLevel: API clients confirm a
		// command only once a later poll reports it, so reporting the
		// device's pending (written, unconfirmed) level would confirm writes
		// the hardware never applied.
		// A managed analog-only light's raw read still confirms the entry's
		// pending level and remembers the level to restore (rawAnalogLevel).
		if raw, err := dl.rawAnalogLevel(); err == nil {
			min, max := dl.briOut.GetMinMax()
			brightness = convertIntRange(raw, min, max, 0, 100)
			if dl.onOut == nil {
				isOn = raw > min
			}
		} else if dl.onOut == nil {
			// Analog-only: the analog output is the on/off state too.
			stateErr = err.Error()
		}
		if dl.onOut == nil {
			isHealthy = dl.briOut.IsHealthy()
		}
	}

	ds := app.DeviceState{
		Name:           dl.name,
		Type:           app.DeviceTypeDimmableLight,
		IsOn:           isOn,
		IsHealthy:      isHealthy,
		IsFaulty:       dl.isFaulty.Load(),
		HomeKitEnabled: !dl.disableHomekit,
		StateError:     stateErr,
		OutputIoId:     outputIoId,
		AnalogIoId:     analogIoId,
		Brightness:     brightness,
	}
	fillAutoOffState(&ds, dl.autoOff, dl)
	return ds
}

func (p *SwKitProvider) buildOutletState(outlet *Outlet) app.DeviceState {
	isOn := false
	isHealthy := true
	stateErr := ""
	outputIoId := ""

	if outlet.output != nil {
		if state, err := outlet.output.GetState(); err == nil {
			isOn = state
		} else {
			stateErr = err.Error()
		}
		isHealthy = isOutputHealthy(outlet.output)
		outputIoId = outlet.output.String()
	}

	ds := app.DeviceState{
		Name:           outlet.name,
		Type:           app.DeviceTypeOutlet,
		IsOn:           isOn,
		IsHealthy:      isHealthy,
		IsFaulty:       outlet.isFaulty.Load(),
		HomeKitEnabled: !outlet.disableHomekit,
		StateError:     stateErr,
		OutputIoId:     outputIoId,
	}
	fillAutoOffState(&ds, outlet.autoOff, outlet)
	return ds
}

func (p *SwKitProvider) buildButtonState(button *Button) app.DeviceState {
	isHealthy := true
	eventInputId := ""
	if button.emitter != nil {
		isHealthy = button.emitter.IsHealthy()
		eventInputId = button.emitter.String()
	}

	var relations []app.ButtonControlRelation
	for _, ctrl := range button.controlThis {
		relations = append(relations, app.ButtonControlRelation{
			EventType:  ctrl.e.String(),
			Action:     ctrl.verb,
			Level:      ctrl.level,
			DeviceName: ctrl.dev.Name(),
		})
	}

	lastEventType, lastEventTime := button.LastEvent()
	lastEventTypeStr := ""
	if !lastEventTime.IsZero() {
		lastEventTypeStr = lastEventType.String()
	}

	return app.DeviceState{
		Name:             button.name,
		Type:             app.DeviceTypeButton,
		IsOn:             false, // Buttons are stateless
		IsHealthy:        isHealthy,
		IsFaulty:         false, // Buttons don't track faulty state
		HomeKitEnabled:   !button.disableHomekit,
		EventInputId:     eventInputId,
		ControlRelations: relations,
		LastEventType:    lastEventTypeStr,
		LastEventTime:    lastEventTime,
	}
}

func (p *SwKitProvider) buildSceneState(scene *Scene) app.DeviceState {
	// One snapshot, so the next index always belongs to this current index.
	idx, next := scene.ToggleInfo()
	return app.DeviceState{
		Name:            scene.name,
		Type:            app.DeviceTypeScene,
		IsOn:            idx != 0, // state 0 is "off" by convention
		IsHealthy:       true,
		HomeKitEnabled:  false, // scenes have no HomeKit representation yet
		SceneStateIndex: idx,
		SceneStateNames: scene.StateNames(),
		SceneNextIndex:  next,
	}
}

// fillSceneSchedule adds the scene's next scheduled attempt (the daemon) or
// its forecast (a program that does not run schedules) to ds. Next takes
// only the scheduler's mutex and does no device I/O.
func fillSceneSchedule(ds *app.DeviceState, sw *SwKit, sc *Scene) {
	s := sw.scheduler
	if s == nil {
		return
	}
	ds.SceneSchedules = s.SceneSchedules(sc)
	var next sceneNextAttempt
	if sw.schedulerEnabled {
		next = s.Next(sc)
	} else {
		next = s.Forecast(sc, s.now().Round(0))
	}
	if next.At.IsZero() {
		return
	}
	ds.SceneNextScheduleAt = next.At.In(s.res.loc)
	ds.SceneNextScheduleIndex = next.StateIndex
}

// PreviewSchedule forecasts one schedule entry for the Scene Studio
// (app.SchedulePreviewer): up to three instants after now, in the
// controller's zone. With draft (an editor's unsaved location) the forecast
// uses it; otherwise the active runtime location, the immutable copy the
// running generation was set up with (not the config the provider may have
// saved since). The SwKit is resolved once, so a preview during a reload
// sees one generation. Errors are the shared validators' messages.
func (p *SwKitProvider) PreviewSchedule(ctx context.Context, entry app.ScheduleEntry, draft *app.Location) (app.SchedulePreview, error) {
	p.mu.RLock()
	sw := p.sw
	p.mu.RUnlock()
	if p.hookResolved != nil {
		p.hookResolved()
	}

	res := newScheduleResolver(nil, nil)
	now := time.Now
	if s := sw.scheduler; s != nil {
		res, now = s.Resolver(), s.now
	}
	// Validate first, then wait for a slot, then check the request is still
	// wanted, and only then touch the shared draft resolvers: a rejected or
	// cancelled request never creates or evicts one (review 2, finding 3).
	if draft != nil {
		if errs := app.ValidateLocation(draft); len(errs) > 0 {
			return app.SchedulePreview{}, errors.Join(errs...)
		}
	}
	rule, err := app.ParseScheduleEntry(app.NormalizeScheduleEntry(entry))
	if err != nil {
		return app.SchedulePreview{}, err
	}
	site := draft
	if site == nil && res.hasSite {
		lat, lon := res.lat, res.lon
		site = &app.Location{Latitude: &lat, Longitude: &lon}
	}
	if err := app.ScheduleLocationError(rule, site); err != nil {
		return app.SchedulePreview{}, err
	}

	release, err := p.acquirePreviewSlot(ctx)
	if err != nil {
		return app.SchedulePreview{}, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return app.SchedulePreview{}, err
	}
	if p.hookPreviewSlot != nil {
		p.hookPreviewSlot()
	}
	// A clock time needs only the zone, which a draft shares with the
	// active resolver: no draft sun cache for it.
	if draft != nil && rule.At.IsSun() {
		res = p.draftResolver(res, draft)
	}

	t := now().Round(0)
	occ, note, err := res.forecastCtx(ctx, rule, t, 3)
	if err != nil {
		return app.SchedulePreview{}, err
	}
	out := app.SchedulePreview{Occurrences: make([]time.Time, 0, len(occ)), Note: note, Now: t.In(res.loc)}
	for _, o := range occ {
		out.Occurrences = append(out.Occurrences, o.In(res.loc))
	}
	out.Zone, _ = t.In(res.loc).Zone()
	return out, nil
}

// acquirePreviewSlot waits for one of the previewSlots forecast slots: it
// gives up with ctx's error when the request is cancelled and with
// app.ErrSchedulePreviewBusy after previewSlotWait. release frees the slot.
func (p *SwKitProvider) acquirePreviewSlot(ctx context.Context) (release func(), err error) {
	p.previewOnce.Do(func() { p.previewSem = make(chan struct{}, previewSlots) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	timer := time.NewTimer(previewSlotWait)
	defer timer.Stop()
	select {
	case p.previewSem <- struct{}{}:
		return func() { <-p.previewSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, app.ErrSchedulePreviewBusy
	}
}

// draftResolver returns the resolver for a draft site in active's zone:
// active itself when the draft is the active site, otherwise one of the
// previewDraftCap resolvers kept for recent drafts (keyed by zone and
// coordinates, -0 read as 0), so repeated previews of one draft share a sun
// cache instead of recomputing it per request. The oldest is dropped.
func (p *SwKitProvider) draftResolver(active scheduleResolver, draft *app.Location) scheduleResolver {
	lat, lon, _ := draft.Coordinates()
	lat, lon = lat+0, lon+0 // -0 -> 0
	if active.hasSite && active.lat == lat && active.lon == lon {
		return active
	}
	p.previewMu.Lock()
	defer p.previewMu.Unlock()
	for _, d := range p.previewDrafts {
		if d.loc == active.loc && d.lat == lat && d.lon == lon {
			return d.res
		}
	}
	res := newScheduleResolver(active.loc, &app.Location{Latitude: &lat, Longitude: &lon})
	if len(p.previewDrafts) >= previewDraftCap {
		p.previewDrafts = append(p.previewDrafts[:0:0], p.previewDrafts[1:]...)
	}
	p.previewDrafts = append(p.previewDrafts, previewDraft{loc: active.loc, lat: lat, lon: lon, res: res})
	return res
}

func isOutputHealthy(output drivers.DigitalOutput) bool {
	if output == nil {
		return false
	}
	return output.IsHealthy()
}

// ToggleDevice toggles the device at the given index
func (p *SwKitProvider) ToggleDevice(index int) app.ControlResult {
	// p.mu is held only long enough to resolve the device from p.sw (via
	// getControllableByIndex); it is released before calling into the device
	// below. Toggle() reaches through to driver output calls that can block
	// indefinitely, and unlike GetState's driver calls, Toggle/SetValue take
	// no context at all, so there is nothing a caller's cancellation could
	// interrupt. Holding the lock across that call would block Reload's
	// p.mu.Lock() (and any other control call) for as long as the driver
	// call hangs. This mirrors the GetState fix; see its comment for the
	// Reload-safety rationale. The device itself was already resolved under
	// the lock, so calling its methods afterwards is safe: Reload only swaps
	// p.sw, it never mutates an already-resolved device.
	p.mu.RLock()
	device, deviceName, _, err := p.getControllableByIndex(index)
	p.mu.RUnlock()
	if err != nil {
		return app.ControlResult{Error: err}
	}
	if device == nil {
		return app.ControlResult{
			DeviceName: deviceName,
			Action:     "toggle",
			Error:      fmt.Errorf("buttons cannot be toggled"),
		}
	}

	// A scene reports the state it actually selected, so the result is
	// authoritative even when another controller toggles it concurrently
	// (re-reading CurrentState afterwards could already see their choice).
	if scene, ok := device.(*Scene); ok {
		if len(scene.StateNames()) == 0 {
			return app.ControlResult{DeviceName: scene.Name(), Action: "toggle"}
		}
		idx, err := scene.ToggleState()
		if errors.Is(err, ErrSceneClosed) {
			// Closed by a reload after the lookup (Q20): nothing was
			// selected, so there is no state to acknowledge.
			return app.ControlResult{DeviceName: scene.Name(), Action: "toggle", Error: err}
		}
		if err != nil {
			// The state is still selected (see Scene.ToggleState); a
			// partial step failure is logged, as Scene.Toggle does, not
			// turned into a failed request.
			scene.logger.Error("scene toggle failed", "scene", scene.Name(), "err", err)
		}
		return app.ControlResult{
			DeviceName: scene.Name(),
			Action:     "toggle",
			NewState:   idx != 0,
			SceneIndex: &idx,
		}
	}

	if err := toggleDevice(device); err != nil {
		return app.ControlResult{DeviceName: device.Name(), Action: "toggle", Error: err}
	}

	// Get new state by reading from the device
	newState, err := p.getDeviceState(device)
	if err != nil {
		return app.ControlResult{DeviceName: device.Name(), Action: "toggle", Error: err}
	}

	return app.ControlResult{
		DeviceName: device.Name(),
		Action:     "toggle",
		NewState:   newState,
	}
}

// deviceCommander is the error-returning command variant of the switchable
// devices: it returns errAutoOffClosed when an auto-off member's command was
// refused because the instance is closing (nothing was read or written).
type deviceCommander interface {
	setValue(on bool) error
	toggle() error
}

// brightnessCommander is the error-returning SetBrightness (DimmableLight).
type brightnessCommander interface {
	setBrightness(pct int) error
}

func toggleDevice(device Controllable) error {
	if c, ok := device.(deviceCommander); ok {
		return c.toggle()
	}
	device.Toggle()
	return nil
}

func setDeviceValue(device Controllable, state bool) error {
	if c, ok := device.(deviceCommander); ok {
		return c.setValue(state)
	}
	if sc, ok := device.(*Scene); ok {
		return setSceneValue(sc, state)
	}
	device.SetValue(state)
	return nil
}

// setSceneValue is Scene.SetValue for the control provider: it returns
// ErrSceneClosed when the scene was closed (by a reload) after it was looked
// up, so that no state is acknowledged (Q20). A step error after the state
// was selected is logged and not returned, as SetValue does: the selection
// is acknowledged.
func setSceneValue(sc *Scene, state bool) error {
	target := 0
	if state {
		if len(sc.states) < 2 {
			// A closed scene is refused here too (review finding 8): the
			// no-op must not acknowledge a state for it.
			if sc.isClosed() {
				return ErrSceneClosed
			}
			sc.logger.Debug("scene SetValue(true) ignored: no non-off state", "scene", sc.name)
			return nil
		}
		target = 1
	}
	if err := sc.Activate(target); err != nil {
		if errors.Is(err, ErrSceneClosed) {
			return err
		}
		sc.logger.Error("scene SetValue failed", "scene", sc.name, "state", state, "err", err)
	}
	return nil
}

// SetDevice sets the device at the given index to the given state
func (p *SwKitProvider) SetDevice(index int, state bool) app.ControlResult {
	// See ToggleDevice for why p.mu is released before the device call below.
	p.mu.RLock()
	device, deviceName, _, err := p.getControllableByIndex(index)
	p.mu.RUnlock()
	if err != nil {
		return app.ControlResult{Error: err}
	}
	if device == nil {
		return app.ControlResult{
			DeviceName: deviceName,
			Action:     actionName(state),
			Error:      fmt.Errorf("buttons cannot be controlled"),
		}
	}

	// Acknowledges the requested state without a read, as before (R12-F3);
	// only a refusal (instance closing) is a failed result.
	if err := setDeviceValue(device, state); err != nil {
		return app.ControlResult{DeviceName: device.Name(), Action: actionName(state), Error: err}
	}

	return app.ControlResult{
		DeviceName: device.Name(),
		Action:     actionName(state),
		NewState:   state,
	}
}

// SetDeviceBrightness sets the brightness (0-100) of the dimmable device at the
// given index. Only dimmable lights support brightness.
func (p *SwKitProvider) SetDeviceBrightness(index int, pct int) app.ControlResult {
	// See ToggleDevice for why p.mu is released before the device call below.
	p.mu.RLock()
	device, deviceName, _, err := p.getControllableByIndex(index)
	p.mu.RUnlock()
	if err != nil {
		return app.ControlResult{Error: err}
	}
	dimmable, ok := device.(Dimmable)
	if !ok {
		return app.ControlResult{
			DeviceName: deviceName,
			Action:     "brightness",
			Error:      fmt.Errorf("device does not support brightness"),
		}
	}

	if bc, ok := device.(brightnessCommander); ok {
		if err := bc.setBrightness(pct); err != nil {
			return app.ControlResult{DeviceName: device.Name(), Action: "brightness", Error: err}
		}
	} else {
		dimmable.SetBrightness(pct)
	}

	newState, err := p.getDeviceState(device)
	if err != nil {
		return app.ControlResult{DeviceName: device.Name(), Action: "brightness", Error: err}
	}
	return app.ControlResult{
		DeviceName: device.Name(),
		Action:     "brightness",
		NewState:   newState,
	}
}

// AdjustDeviceBrightness changes the brightness of the dimmable device at the
// given index by delta (relative, may be negative), clamped to 0-100. Mirrors
// the brightness_up/brightness_down logic in applyVerb.
func (p *SwKitProvider) AdjustDeviceBrightness(index int, delta int) app.ControlResult {
	// See ToggleDevice for why p.mu is released before the device calls below.
	p.mu.RLock()
	device, deviceName, _, err := p.getControllableByIndex(index)
	p.mu.RUnlock()
	if err != nil {
		return app.ControlResult{Error: err}
	}
	dimmable, ok := device.(Dimmable)
	if !ok {
		return app.ControlResult{
			DeviceName: deviceName,
			Action:     "brightness",
			Error:      fmt.Errorf("device does not support brightness"),
		}
	}

	if adj, ok := device.(brightnessAdjuster); ok {
		// One command (read, compute, write); fails on a read error or a
		// refusal, as the two steps below do on a read error.
		if err := adj.adjustBrightness(delta); err != nil {
			return app.ControlResult{DeviceName: device.Name(), Action: "brightness", Error: err}
		}
	} else {
		cur, err := dimmable.GetBrightness()
		if err != nil {
			return app.ControlResult{
				DeviceName: device.Name(),
				Action:     "brightness",
				Error:      err,
			}
		}
		dimmable.SetBrightness(cur + delta) // SetBrightness clamps to 0-100
	}

	newState, err := p.getDeviceState(device)
	if err != nil {
		return app.ControlResult{DeviceName: device.Name(), Action: "brightness", Error: err}
	}
	return app.ControlResult{
		DeviceName: device.Name(),
		Action:     "brightness",
		NewState:   newState,
	}
}

// ActivateSceneState activates the given state of the scene with the given
// name, applying its immediate steps and scheduling its delayed ones. A
// partial failure still leaves the state active (see Scene.Activate) and is
// reported in the result's Error.
func (p *SwKitProvider) ActivateSceneState(name string, stateIndex int) app.ControlResult {
	// See ToggleDevice for why p.mu is released before the scene call below:
	// Activate reaches into drivers and can block.
	p.mu.RLock()
	var scene *Scene
	for _, sc := range p.sw.scenes {
		if sc.name == name {
			scene = sc
			break
		}
	}
	p.mu.RUnlock()
	if scene == nil {
		return app.ControlResult{DeviceName: name, Action: "activate", Error: fmt.Errorf("%w: %q (save the scene first)", app.ErrSceneNotFound, name)}
	}
	names := scene.StateNames()
	if stateIndex < 0 || stateIndex >= len(names) {
		return app.ControlResult{DeviceName: name, Action: "activate", Error: fmt.Errorf("%w: %q has no state #%d", app.ErrSceneNotFound, name, stateIndex)}
	}
	err := scene.Activate(stateIndex)
	return app.ControlResult{
		DeviceName: name,
		Action:     "activate " + names[stateIndex],
		NewState:   stateIndex != 0,
		Error:      err,
	}
}

// SetDeviceValueFor sets the controllable device at the given index to state for
// the given duration (seconds), then reverts to its prior state.
func (p *SwKitProvider) SetDeviceValueFor(index int, state bool, seconds int) app.ControlResult {
	// See ToggleDevice for why p.mu is released before the device call below.
	// sw is also captured under the lock here, since the call below goes
	// through sw.SetDeviceValueFor rather than the device directly.
	p.mu.RLock()
	sw := p.sw
	device, deviceName, _, err := p.getControllableByIndex(index)
	p.mu.RUnlock()
	if err != nil {
		return app.ControlResult{Error: err}
	}
	if device == nil {
		return app.ControlResult{
			DeviceName: deviceName,
			Action:     actionName(state),
			Error:      fmt.Errorf("buttons cannot be controlled"),
		}
	}
	if seconds <= 0 {
		return app.ControlResult{
			DeviceName: device.Name(),
			Action:     actionName(state),
			Error:      fmt.Errorf("duration must be positive"),
		}
	}

	if err := sw.SetDeviceValueFor(device, state, time.Duration(seconds)*time.Second); err != nil {
		return app.ControlResult{
			DeviceName: device.Name(),
			Action:     fmt.Sprintf("%s for %ds", actionName(state), seconds),
			Error:      err,
		}
	}

	return app.ControlResult{
		DeviceName: device.Name(),
		Action:     fmt.Sprintf("%s for %ds", actionName(state), seconds),
		NewState:   state,
	}
}

// getControllableByIndex returns the Controllable device at the given index
// Device order matches GetState(): lights -> colorLights -> dimmableLights -> outlets -> buttons -> scenes
// Returns nil Controllable for buttons since they don't implement the interface
func (p *SwKitProvider) getControllableByIndex(index int) (Controllable, string, app.DeviceType, error) {
	lightsCount := len(p.sw.lights)
	colorLightsCount := len(p.sw.colorLights)
	dimmableLightsCount := len(p.sw.dimmableLights)
	outletsCount := len(p.sw.outlets)
	buttonsCount := len(p.sw.buttons)
	scenesCount := len(p.sw.scenes)

	if index < 0 || index >= lightsCount+colorLightsCount+dimmableLightsCount+outletsCount+buttonsCount+scenesCount {
		return nil, "", "", fmt.Errorf("device index %d out of range", index)
	}

	// Lights
	if index < lightsCount {
		return p.sw.lights[index], p.sw.lights[index].name, app.DeviceTypeLight, nil
	}
	index -= lightsCount

	// ColorLights
	if index < colorLightsCount {
		return p.sw.colorLights[index], p.sw.colorLights[index].name, app.DeviceTypeColorLight, nil
	}
	index -= colorLightsCount

	// DimmableLights
	if index < dimmableLightsCount {
		return p.sw.dimmableLights[index], p.sw.dimmableLights[index].name, app.DeviceTypeDimmableLight, nil
	}
	index -= dimmableLightsCount

	// Outlets
	if index < outletsCount {
		return p.sw.outlets[index], p.sw.outlets[index].name, app.DeviceTypeOutlet, nil
	}
	index -= outletsCount

	// Buttons - return nil for Controllable since they don't implement the interface
	if index < buttonsCount {
		return nil, p.sw.buttons[index].name, app.DeviceTypeButton, nil
	}
	index -= buttonsCount

	// Scenes
	if index < scenesCount {
		return p.sw.scenes[index], p.sw.scenes[index].name, app.DeviceTypeScene, nil
	}

	return nil, "", "", fmt.Errorf("device index %d out of range", index)
}

// getDeviceState reads the current on/off state from the device, after a
// toggle or a brightness command. For an auto-off member the read goes
// through the controller (R11-F1): refused without a driver call when the
// instance is closing (errAutoOffClosed, the only error returned), counted
// in flight otherwise. A failed read reports off, as before.
func (p *SwKitProvider) getDeviceState(device Controllable) (bool, error) {
	if m, ok := device.(autoOffMember); ok {
		if handled, state, err := autoOffOf(device).readState(m, func() (bool, error) { return readDeviceState(device) }); handled {
			if errors.Is(err, errAutoOffClosed) {
				return false, err
			}
			return err == nil && state, nil
		}
	}
	state, err := readDeviceState(device)
	return err == nil && state, nil
}

// readDeviceState is the device's own on/off reading.
func readDeviceState(device Controllable) (bool, error) {
	switch d := device.(type) {
	case *Light:
		if d.output != nil {
			return d.output.GetState()
		}
	case *ColorLight:
		if d.onDigitalOut != nil {
			return d.onDigitalOut.GetState()
		}
	case *DimmableLight:
		// GetState covers both the digital-output and analog-only wiring.
		return d.GetState()
	case *Outlet:
		if d.output != nil {
			return d.output.GetState()
		}
	case *Scene:
		return d.CurrentState() != 0, nil
	}
	return false, nil
}

// fillAutoOffState adds the device's auto-off period and the running deadline
// of its power output to ds. Both come from the controller's own state (a
// short lock, never a driver call); the period is reported whether or not
// timers run in this program, the deadline only where they do.
func fillAutoOffState(ds *app.DeviceState, c *autoOffController, m autoOffMember) {
	ds.AutoOffSeconds = int(c.periodOf(m) / time.Second)
	if at, ok := c.deadlineOf(m); ok && c.Enabled() {
		ds.AutoOffAt = at
	}
}

// autoOffOf is the auto-off controller a switchable device was built with
// (nil for other devices, or one built outside Setup).
func autoOffOf(device Controllable) *autoOffController {
	switch d := device.(type) {
	case *Light:
		return d.autoOff
	case *ColorLight:
		return d.autoOff
	case *DimmableLight:
		return d.autoOff
	case *Outlet:
		return d.autoOff
	}
	return nil
}

func actionName(state bool) string {
	if state {
		return "on"
	}
	return "off"
}

// ToggleIoOutput toggles a raw IO output by driver name and output index
func (p *SwKitProvider) ToggleIoOutput(driverName string, outputIndex int) error {
	// See ToggleDevice for why p.mu is released before the driver call below.
	p.mu.RLock()
	driver, ok := p.sw.ioDrivers[driverName]
	p.mu.RUnlock()
	if !ok {
		return fmt.Errorf("driver %q not found", driverName)
	}
	toggler, ok := driver.(drivers.IoOutputToggler)
	if !ok {
		return fmt.Errorf("driver %q does not support output toggling", driverName)
	}
	return toggler.ToggleOutput(outputIndex)
}

// SetIoAnalogOutput sets a raw analog IO output by driver name and output index.
func (p *SwKitProvider) SetIoAnalogOutput(driverName string, outputIndex int, value int) error {
	// See ToggleDevice for why p.mu is released before the driver call below.
	p.mu.RLock()
	driver, ok := p.sw.ioDrivers[driverName]
	p.mu.RUnlock()
	if !ok {
		return fmt.Errorf("driver %q not found", driverName)
	}
	setter, ok := driver.(drivers.IoAnalogOutputSetter)
	if !ok {
		return fmt.Errorf("driver %q does not support analog output setting", driverName)
	}
	return setter.SetAnalogOutput(outputIndex, value)
}
