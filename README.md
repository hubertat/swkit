# swkit
swkit - HomeKit enabled switch/input/roller shutter switch, monitor

## features
* HomeKit enabled (github.com)
* switch/button input
* light output
* input - light output relation
* outlet output
* thermostat output
* influx sensor (temperature for thermostat)

## Presto wall panel

`presto/` holds a touch-screen panel app for the Pimoroni Presto that controls
swkit over its control API (lights, outlets, scenes, button presses). It's a
separate MicroPython program, see [presto/README.md](presto/README.md).

## usage

### mcp23017

#### config

Mcp23017 driver struct have four exposed fields and it looks in `config.json` as follows:
```
Mcp23017 struct {
	BusNo         uint8
	DevNo         uint8
	InvertInputs  bool
	InvertOutputs bool
}
```

It is *important* to note, that `DevNo` max value is 8, and it is not actual device address.
*github.com/racerxdl/go-mcp23017* library is calculating device address like this:
```
_Address  = 0x20
(...)
dev, err := i2c.NewI2C(_Address+devNum, int(bus))
```
no idea why, (mentioned line here)[https://github.com/racerxdl/go-mcp23017/blob/c8f9b9777b0e917fd5ad51254da02d083311e452/mcp23017.go#L140]

So basically, if your i2c detect `sudo i2cdetect -y 1` lists something like this:
```
     0  1  2  3  4  5  6  7  8  9  a  b  c  d  e  f
00:          -- -- -- -- -- -- -- -- -- -- -- -- -- 
10: -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- 
20: 20 21 -- -- -- -- -- -- -- -- -- -- -- -- -- -- 
30: -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- 
40: -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- 
50: -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- 
60: -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- -- 
70: -- -- -- -- -- -- -- --   
```
Your first device (0x20) will be DevNo = 0 and second device (0x21) is DevNo = 1.

### auto off

Lights, dimmable lights, color lights and outlets take an optional `AutoOffSeconds` (0 or absent: never; at most 86400). Switching the device on starts a timer, switching it on again restarts it, switching it off cancels it. When it runs out swkit switches the device off.

```json
{ "Name": "Bathroom fan", "DigitalOutName": "shelly|d_out|fan-1:0", "AutoOffSeconds": 1800 }
```

The config editors (TUI and web) show the field as "Auto off" and accept `30m`, `1h30m`, `90s` or plain seconds; fractions and anything over 24 h are rejected. The remaining time is shown in the TUI, the diagnostics page, the control page (`off in 12m`), the Presto panel and the AI agent tools. Color lights cannot be edited in the editors, set the field in `config.json`; note that no built-in driver provides an RGBW output today, so a color light cannot actually be set up from a config yet (the field takes effect once a driver offers one). A value out of range in a hand-edited config is refused on reload and the running config stays active.

Limits:

* Only the daemon enforces timers. The standalone TUI (`cmd/tui`) shows the setting and says timers are not running there.
* A device switched on outside swkit (wall switch, other controller, raw I/O in the TUI) gets its timer when swkit first reads it as on: at once for GPIO and MCP23017, after the Shelly MQTT report, up to 20 s later for Grenton. Wago serves each successful poll result for one second only, so swkit notices a switch-on after the next poll only if it can read the output within that second; other Modbus traffic holds the same lock, so with a long poll interval (tens of seconds) a poll can be missed and the switch-on is noticed one or more polls later, and one shorter than a poll interval may not be noticed at all. For 30 s after swkit itself writes to an output (longer for a slowly polled Wago) a change made outside swkit is not noticed. An off-then-on between two readings looks like "still on".
* Running timers are not saved. After a restart or reload, a device found on gets a full period.
* A rejected off is retried after the shorter of the period and 60 s, until it is accepted or the device is read off or commanded in between.
* An off the driver accepted but the device did not carry out (a lost MQTT message, Grenton skipping a write that matches its stale cache) cannot be told apart from someone switching the device on again right after it. The first usable reading after the trust window (30 s, longer for a slowly polled Wago) that shows the device on starts a fresh full period, and the off is written again at its end. While the driver cannot be read there is no second attempt.
* swkit believes a driver that keeps reporting a wrong state as healthy.
* Devices on one output share one timer with the shortest period (setup warns). Two outputs for one load are independent, for example a Shelly dimmer component used as `d_out` by one device and as `a_out` by an analog-only one; setup warns, and configure auto off on one of them. An analog output that is brightness for one device and power for an analog-only one is not supported.
* Auto off wins over "turn on for N seconds": when it switches a device off, the pending revert is cancelled.
* A brightness or colour change restarts a running period; on a light with a separate power output it never starts one. On an analog-only light the level is the power: a positive level switches it on and starts the period, the minimum level switches it off.
* On reload or shutdown, auto-off waits up to 10 s for its own driver calls already in progress (at most one write per managed output, plus its readings); everything queued behind them is refused. A write stuck longer can still reach the hardware, on or off, after the new config started. The 10 s bound covers only these auto-off calls: the reload also waits, separately and without a bound, for the sync ticker to stop and for every driver's `Close`.
* A repeated "on" from HomeKit does not restart the timer: the HomeKit library (`github.com/brutella/hap`) drops a remote write equal to the value it already holds, so it never reaches swkit. The Home app does not normally send one (tapping an on tile sends off). Buttons, scenes, the web pages, the TUI and the agent do restart it.
* There is no "keep on this time" override; switch the device on again to restart the period.

Rollout: nothing changes until a period is configured; a timer takes effect at the next start or reload. Rolling back to an older binary ignores `AutoOffSeconds` and an editor save with it drops the field; every save writes a timestamped backup next to the config, restore from that after rolling forward again. Upgrade the daemon and the standalone TUI together.

### scene schedules

A scene state can switch on its own at a set time. Add `Schedules` to the state that should be selected; each entry is one trigger:

```json
{
  "Location": { "Latitude": 52.2297, "Longitude": 21.0122 },
  "Scenes": [
    {
      "Name": "Porch",
      "Devices": ["Porch lamp"],
      "States": [
        { "Name": "Off", "Actions": ["off:Porch lamp"],
          "Schedules": [ { "At": "23:30" }, { "At": "sunrise+15m" } ] },
        { "Name": "On", "Actions": ["on:Porch lamp"],
          "Schedules": [
            { "At": "sunset-30m", "OnlyFromOff": true },
            { "At": "06:00", "Days": ["Mon", "Tue", "Wed", "Thu", "Fri"] },
            { "At": "16:00", "Date": "12-24" },
            { "At": "18:00", "Date": "2026-12-31" }
          ] }
      ]
    }
  ]
}
```

* `At` (required): a clock time `HH:MM` (24 h), or `sunrise`, `sunset`, `dawn` or `dusk`, optionally followed by `+` or `-` and a duration in whole minutes, at most 12 h (`sunset-30m`, `sunrise+1h15m`). Dawn and dusk are when the sun is 6 degrees below the horizon.
* `Days`: weekdays (`Mon` to `Sun`) the entry applies to; absent means every day.
* `Days` and `Date` select the *anchor date*: the date whose clock time or sun event the entry is computed from. An offset can move the firing time into the day before or after, and the filter still applies to the anchor date, not to the day it fires: `sunrise-12h` with `"Days": ["Mon"]` fires on Sunday evening (12 h before Monday's sunrise), and a Friday-only `sunset+5h` can fire early on Saturday.
* `Date`: `2026-12-24` fires once, `12-24` every year (`02-29` only in leap years). `Date` and `Days` cannot be combined.
* `OnlyFromOff`: carry the entry out only if the scene is in state 0 ("Off") at that moment. This is swkit's own record of the scene, not a reading of the lamps: lights switched on by hand leave the scene at 0, and after a restart every scene is at 0.
* Two entries of one state with the same `At`, `Days` and `Date` are refused.

Times use the controller's own clock and its local time zone (a zone change on the host takes effect after a restart).

**Location.** Sun times need the top-level `Location` (latitude north positive, longitude east positive, as decimal degrees; `0` is valid). It is required only when some entry uses a sun time. There is no city list: any offline list is either large or too coarse (one default city can be tens of minutes off sunset elsewhere in the same country). Take the coordinates from a map.

**Where to edit.** In the web diagnostics page, Scene Studio: a "Schedule" section per state with a live preview of the next times, and a Location dialog. The terminal UI shows schedules and the next change but does not edit them. The control page, the Presto panel (scene detail), the diagnostics page, the terminal UI and the AI agent tools show a scene's next scheduled change. Duplicating a scene or state in Scene Studio does not copy its schedules (the copy would fire at the same times).

**What is logged.** Every scheduled attempt writes a line naming the scene, state, entry and due time: the scene switched to the state (info); it switched but the scene call then returned an error (warning, second line); skipped because of `OnlyFromOff` (info); dropped (warning) because it was too late, the clock moved, the program was stopping, the scene was closed by a reload, or the scene's queue overflowed. A rule with no occurrence on a day (a skipped DST hour, no sunset) is logged once per date, for the most recent 400 logged dates of a run (a date logged longer ago than that, reached again by a large clock change, can be logged again). Some device write failures are not reported at all: several device types discard a failed driver write (for example a Wago write error), so the scene is still recorded as switched and nothing is logged or retried.

Limits:

* Late wake and clock steps: an attempt is carried out if the scene gets to it within 5 minutes of the due time. So a slow wake, a suspend, or a clock step forward that lands at most 5 minutes past a due time still fires it (with the clock at 07:50, a step to 08:02 fires the 08:00 entry); a time more than 5 minutes past due is dropped and logged, and nothing older is ever replayed. Nothing that was due before a program start or a config reload is fired, however recent. The 5 minutes bound when the state is selected, not when the lamps have switched: if a device call hangs, the steps run later.
* Clock set back: nothing fires until the clock passes the point already reached again, so a time in the re-lived span does not fire a second time (and one that had not fired in it does not fire either). A clock that went back more than 25 h is instead taken as a corrected wrong clock: the reached point is reset to the new time (logged as a warning) and scheduling continues from there.
* Daylight saving: a local time skipped by the spring change does not fire that day; a time repeated in autumn fires once, at the first occurrence.
* A day without the sun event (polar day or night; for dawn and dusk, nights that never get that dark) does not fire that day and is logged. At far-northern latitudes a sun event that drifts across local midnight is assigned to the date it falls on, so one evening a year may get no trigger; this is not an issue in Poland.
* Clock: nothing fires while the clock reads before 2026-01-01 00:00 UTC (a fixed instant, whatever the time zone), and the UIs say the schedule is waiting for the clock; when it becomes plausible, scheduling starts fresh without replay. A wrong but plausible clock cannot be detected. A Raspberry Pi has no battery clock: use an RTC module, and start swkit after the clock is set (for example `After=time-sync.target` and `Wants=time-sync.target` in `swkit.service`, with a working time-sync service).
* Only the daemon (`cmd/app`) runs schedules. The standalone terminal UI shows them as forecasts and says they are not running there; running them in both would fire every entry twice.
* Scheduled scenes are ordinary activations: two scenes that share a device, a driver or call one another behave like two manual activations (the last write wins, no arbitration); a nested scene call waits in the target scene's queue. A scheduled activation cancels the previous state's pending `after:` steps and restarts the toggle timeout.
* A device write that fails during a scheduled activation is not retried and is reported only as far as the scene path returns it (see above).
* A scene that was closed by a reload or shutdown does nothing, for every caller (manual, button, nested step, scheduled); before schedules, its immediate steps still applied.
* Saving the config from an editor is not atomic: swkit writes the backup first and then the file in place, so a write that fails part-way can leave a damaged `config.json`. Every save first writes a timestamped backup next to the config (`config.json.2026-11-30_12-00-00`, with `-2`, `-3` added rather than overwriting one made in the same second); after a failed save restore the newest backup that is valid JSON. A reload that reads the file while it is being written can fail to parse and keeps the running configuration.

Rollout and rollback: nothing changes until a schedule is configured. An older binary (daemon or standalone terminal UI) ignores `Schedules` and `Location`, and an editor save with it removes both from the file; upgrade the daemon and the terminal UI together, and after a rollback restore the timestamped backup. A binary from before this change overwrites a backup made in the same second, so after a rollback do not retry a failed save at once.

## todo

* mcp23017 support (input/output)
* Influx logging - outputs state/state change
* 1wire sensor support (thermostat)
* remote iodriver - outputs to other swkit instance

## readonly raspberry OS

https://github.com/hubertat/readonlyrpi

