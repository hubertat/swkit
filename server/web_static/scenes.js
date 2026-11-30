/* swkit scene studio
 *
 * A visual editor for scenes, at /scenes. It edits the same config as the
 * Schema tab (GET/POST /api/config/edit, with the same revision handshake),
 * but only touches Scenes (and, when a scene is renamed or deleted, the button
 * relations and scene steps that point at it).
 *
 * Model
 * -----
 * A scene state's config is a list of step strings (see app.ParseSceneStep):
 * "on:Kitchen", "brightness:60:Hall", "after:10m:off:Hall". The studio groups
 * them into "moments": one device at one point in time, with an optional
 * power part (on/off/toggle) and an optional brightness part (set/up/down),
 * because a dimmable light's on/off and level are independent outputs and
 * people think of "Hall on at 60%" as one thing. A moment serializes back to
 * at most two steps with the same delay. Strings the studio cannot read are
 * kept verbatim and shown as such, never dropped.
 *
 * Scenes untouched in a session are sent back exactly as they were loaded, so
 * opening and saving never reformats someone's hand-written config.
 *
 * Scene devices
 * -------------
 * Every scene has a Devices list: its steps may only drive those devices,
 * the board shows only them, and a device with no step in a state means "no
 * change". A scene loaded without one is treated as having an empty list,
 * which is reported as a problem ("add at least one device") until devices
 * are added; it is still sent back verbatim while untouched.
 *
 * Schedules
 * ---------
 * A state's Schedules are the times the scene switches to it on its own
 * (app.ScheduleEntry). They belong to the state, so they move with it, are
 * deleted with it (after a confirmation naming them), and are never copied
 * by Duplicate (a copy would be a second trigger at the same time). The
 * controller's Location (for sun-relative times) is edited here too and is
 * part of the dirty check, Discard and Save like the scenes.
 */
(function () {
    'use strict';

    // ---------- constants ----------

    // Delay snap points (seconds) for dragging and keyboard nudging.
    const SNAP_S = [0, 1, 2, 3, 5, 10, 15, 20, 30, 45, 60, 90, 120, 180, 300, 420, 600, 900, 1200, 1800,
        2700, 3600, 5400, 7200, 10800, 14400, 21600, 28800, 43200, 64800, 86400];
    // Ruler tick candidates (seconds); thinned to fit the track width.
    const TICK_S = [0, 5, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 14400, 28800, 43200, 86400];
    const DELAY_PRESETS_S = [5, 30, 60, 300, 900, 1800, 3600];
    const MAX_DELAY_MS = 24 * 3600 * 1000;
    // Toggle timeout presets (seconds); 0 = off. Max mirrors app.MaxSceneStepDelay.
    const TIMEOUT_PRESETS_S = [0, 300, 900, 1800, 3600, 7200];
    const MAX_TIMEOUT_S = 86400;
    const SCALE_K = 10; // seconds; knee of the log-like time scale

    const ICON = {
        light: '<svg viewBox="0 0 24 24"><path d="M9 18h6M10 21h4"/><path d="M12 3a6 6 0 0 0-3.6 10.8c.7.6 1.1 1.3 1.1 2.2h5c0-.9.4-1.6 1.1-2.2A6 6 0 0 0 12 3z"/></svg>',
        color_light: '<svg viewBox="0 0 24 24"><path d="M12 3a9 9 0 1 0 0 18c1 0 1.6-.8 1.6-1.6 0-.5-.2-.9-.5-1.2-.3-.3-.5-.7-.5-1.2 0-.9.7-1.6 1.6-1.6H16a5 5 0 0 0 5-5C21 6.5 17 3 12 3z"/><circle cx="7.5" cy="11" r="1.2"/><circle cx="10.5" cy="7" r="1.2"/><circle cx="15.5" cy="7.5" r="1.2"/></svg>',
        dimmable_light: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/></svg>',
        outlet: '<svg viewBox="0 0 24 24"><rect x="4" y="4" width="16" height="16" rx="4.5"/><path d="M9.5 9.5v2M14.5 9.5v2M10 15.5h4"/></svg>',
        scene: '<svg viewBox="0 0 24 24"><path d="M11 3l1.7 4.6L17.3 9.3l-4.6 1.7L11 15.6 9.3 11 4.7 9.3l4.6-1.7z"/><path d="M18 14l.8 2.2L21 17l-2.2.8L18 20l-.8-2.2L15 17l2.2-.8z"/></svg>',
        play: '<svg viewBox="0 0 24 24"><path d="M8 5.5v13l10.5-6.5z"/></svg>',
        plus: '<svg viewBox="0 0 24 24"><path d="M12 5v14M5 12h14"/></svg>',
        copy: '<svg viewBox="0 0 24 24"><rect x="8" y="8" width="12" height="12" rx="2.5"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></svg>',
        trash: '<svg viewBox="0 0 24 24"><path d="M4 7h16M10 11v6M14 11v6M6 7l1 12a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2l1-12M9 7V4h6v3"/></svg>',
        left: '<svg viewBox="0 0 24 24"><path d="M15 6l-6 6 6 6"/></svg>',
        right: '<svg viewBox="0 0 24 24"><path d="M9 6l6 6-6 6"/></svg>',
        clock: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 2"/></svg>',
        close: '<svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg>',
        off: '<svg viewBox="0 0 24 24"><path d="M12 3v8"/><path d="M6.6 6.6a8 8 0 1 0 10.8 0"/></svg>',
        check: '<svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>',
    };

    const TYPE_LABEL = {
        light: 'Light', dimmable_light: 'Dimmable light', color_light: 'Color light',
        outlet: 'Outlet', scene: 'Scene',
    };

    // ---------- state ----------

    const S = {
        loaded: false,
        loading: false,
        loadError: null,
        config: null,      // last loaded EditableConfig (Scenes replaced on save)
        meta: null,
        revision: '',
        scenes: [],        // working copy, see sceneFromConfig
        baseline: '',      // signature() right after load/save
        buttonsBaseline: '',
        location: null,    // working copy of config.Location ({Latitude, Longitude}) or null
        locationBaseline: 'null',
        sel: { scene: null, state: null, device: null, moment: null },
        live: null,
        saving: false,
        saveErrors: [],
        conflict: false,
        running: false,
        root: null,
        dialog: null,      // open <dialog>, see openDialog
    };
    let seq = 0;
    let orderSeq = 1e6;

    // ---------- small helpers ----------

    function h(tag, attrs) {
        const el = document.createElement(tag);
        if (attrs) {
            for (const k of Object.keys(attrs)) {
                const v = attrs[k];
                if (v === null || v === undefined || v === false) continue;
                if (k === 'class') el.className = v;
                else if (k === 'html') el.innerHTML = v; // trusted static markup only
                else if (k === 'style' && typeof v === 'object') Object.assign(el.style, v);
                else if (k.indexOf('on') === 0) el.addEventListener(k.slice(2), v);
                else el.setAttribute(k, v === true ? '' : v);
            }
        }
        for (let i = 2; i < arguments.length; i++) append(el, arguments[i]);
        return el;
    }

    function append(el, c) {
        if (c === null || c === undefined || c === false) return;
        if (Array.isArray(c)) { c.forEach(x => append(el, x)); return; }
        el.appendChild(c instanceof Node ? c : document.createTextNode(String(c)));
    }

    function icon(name, cls) {
        return h('span', { class: 'ss-ico' + (cls ? ' ' + cls : ''), 'aria-hidden': 'true', html: ICON[name] || ICON.light });
    }

    function uid() { return 'k' + (++seq); }
    function clamp(v, lo, hi) { return Math.max(lo, Math.min(hi, v)); }
    function isBri(verb) { return verb === 'brightness' || verb === 'brightness_up' || verb === 'brightness_down'; }
    function deepCopy(x) { return JSON.parse(JSON.stringify(x)); }

    // fmtDelayGo mirrors app.FormatStepDelay: the compact form written to config.
    function fmtDelayGo(ms) {
        if (ms <= 0) return '0s';
        let out = '';
        const hr = Math.floor(ms / 3600000); ms -= hr * 3600000;
        const mn = Math.floor(ms / 60000); ms -= mn * 60000;
        const sc = Math.floor(ms / 1000); ms -= sc * 1000;
        if (hr) out += hr + 'h';
        if (mn) out += mn + 'm';
        if (sc) out += sc + 's';
        if (ms) out += ms + 'ms';
        return out;
    }

    // fmtDelayHuman is the label people read: "5 s", "1 min 30 s", "2 h".
    function fmtDelayHuman(ms) {
        if (ms <= 0) return 'At start';
        const s = Math.round(ms / 1000);
        if (ms < 1000) return ms + ' ms';
        if (s < 60) return s + ' s';
        const hr = Math.floor(s / 3600), mn = Math.floor((s % 3600) / 60), sc = s % 60;
        if (hr) return hr + ' h' + (mn ? ' ' + mn + ' min' : '');
        return mn + ' min' + (sc ? ' ' + sc + ' s' : '');
    }

    function fmtDelayShort(ms) {
        if (ms <= 0) return '0';
        const s = Math.round(ms / 1000);
        if (s < 60) return s + 's';
        if (s < 3600) return (s % 60 ? (s / 60).toFixed(1).replace(/\.0$/, '') : s / 60) + 'm';
        return (s % 3600 ? (s / 3600).toFixed(1).replace(/\.0$/, '') : s / 3600) + 'h';
    }

    // parseGoDuration accepts the Go syntax used in config ("1m30s", "1.5h",
    // "500ms"); parseDelayInput also takes a bare number as seconds.
    function parseGoDuration(str) {
        const s = String(str).trim();
        if (!s) return null;
        const re = /(\d+(?:\.\d+)?)(ms|h|m|s)/gy;
        let total = 0, m, consumed = 0;
        while ((m = re.exec(s)) !== null) {
            const n = parseFloat(m[1]);
            total += n * ({ ms: 1, s: 1000, m: 60000, h: 3600000 })[m[2]];
            consumed = re.lastIndex;
        }
        if (consumed !== s.length) return null;
        return Math.round(total);
    }

    function parseDelayInput(str) {
        const s = String(str).trim().toLowerCase().replace(/\s+/g, '').replace(/min$/, 'm').replace(/sec$/, 's');
        if (/^\d+(\.\d+)?$/.test(s)) return Math.round(parseFloat(s) * 1000);
        return parseGoDuration(s);
    }

    // ---------- config <-> model ----------

    // parseStep mirrors app.ParseSceneStep / app.ParseAction.
    function parseStep(str) {
        let parts = String(str || '').split(':');
        let delay = 0, delayRaw = null;
        if ((parts[0] || '').toLowerCase() === 'after') {
            if (parts.length < 3) return null;
            delay = parseGoDuration(parts[1]);
            if (delay === null || delay < 0 || delay > MAX_DELAY_MS || delay % 1 !== 0) return null;
            delayRaw = parts[1];
            parts = parts.slice(2);
        }
        const verb = (parts[0] || '').toLowerCase();
        if (verb === 'on' || verb === 'off' || verb === 'toggle') {
            if (parts.length !== 2) return null;
            return { delay: delay, delayRaw: delayRaw, verb: verb, level: 0, device: parts[1] };
        }
        if (isBri(verb)) {
            if (parts.length !== 3 || !/^[+-]?\d+$/.test(parts[1])) return null;
            return { delay: delay, delayRaw: delayRaw, verb: verb, level: parseInt(parts[1], 10), device: parts[2] };
        }
        return null;
    }

    function newMoment(device, delay) {
        return { id: uid(), device: device, delay: delay || 0, delayRaw: null, power: null, bri: null, order: orderSeq++, briFirst: null };
    }

    // stateFromConfig groups a state's steps into moments without ever
    // changing what they do. Steps run in list order (steps sharing a delay
    // run in config order, see scene.go), so two steps are merged only when
    // they are adjacent in the list, for the same device and delay, and
    // fill different slots (power vs brightness). "on:A, off:A,
    // brightness:60:A" therefore stays three steps in that order rather than
    // becoming "on + 60%, then off".
    function stateFromConfig(st) {
        const moments = [], raw = [];
        let last = null;
        (st.Actions || []).forEach(function (a, i) {
            const p = parseStep(a);
            if (!p) { raw.push({ id: uid(), text: a, order: i }); last = null; return; }
            const slot = isBri(p.verb) ? 'bri' : 'power';
            let m = last && last.device === p.device && last.delay === p.delay && last[slot] === null ? last : null;
            if (!m) {
                // briFirst records the loaded step order so an untouched
                // moment serializes exactly as written.
                m = { id: uid(), device: p.device, delay: p.delay, delayRaw: p.delayRaw, power: null, bri: null, order: i, briFirst: slot === 'bri' };
                moments.push(m);
            }
            if (slot === 'bri') m.bri = { verb: p.verb, level: p.level };
            else m.power = p.verb;
            last = m;
        });
        const state = { id: uid(), name: st.Name || '', moments: moments, raw: raw, origActions: (st.Actions || []).slice(), baseSer: '',
            schedules: (st.Schedules || []).map(e => deepCopy(e)) };
        state.baseSer = JSON.stringify(buildActions(state));
        return state;
    }

    // serializeState returns the state's step strings. A state whose steps
    // were not touched in this session is returned exactly as loaded, so
    // renaming a state (or a scene) never rewrites its steps.
    function serializeState(st) {
        const out = buildActions(st);
        if (st.origActions && JSON.stringify(out) === st.baseSer) return st.origActions.slice();
        return out;
    }

    // buildActions writes moments and unreadable steps back in list order
    // (order). New moments get an order past every loaded step, so they are
    // appended; moving a step in time keeps its place in the list.
    function buildActions(st) {
        const items = st.moments.map(m => ({ order: m.order, m: m })).concat(st.raw.map(r => ({ order: r.order, raw: r })));
        items.sort((a, b) => a.order - b.order);
        const out = [];
        items.forEach(function (it) {
            if (it.raw) { out.push(it.raw.text); return; }
            const m = it.m;
            if (!m.power && !m.bri) return;
            const prefix = m.delay > 0 ? 'after:' + (m.delayRaw || fmtDelayGo(m.delay)) + ':' : '';
            const pw = m.power ? prefix + m.power + ':' + m.device : null;
            const br = m.bri ? prefix + m.bri.verb + ':' + m.bri.level + ':' + m.device : null;
            // A moment edited here sets the level before switching on, so a
            // dimmable light never flashes at its previous level.
            const briFirst = m.briFirst === null ? m.power === 'on' : m.briFirst;
            (briFirst ? [br, pw] : [pw, br]).forEach(x => { if (x) out.push(x); });
        });
        return out;
    }

    function sceneFromConfig(sc) {
        const s = {
            id: uid(),
            name: sc.Name || '',
            disableHomekit: !!sc.DisableHomekit,
            // A scene without a list gets an empty one, which localProblems
            // reports; there is no device-less mode.
            devices: Array.isArray(sc.Devices) ? sc.Devices.slice() : [],
            toggleTimeout: typeof sc.ToggleTimeoutSeconds === 'number' ? sc.ToggleTimeoutSeconds : 0,
            states: (sc.States || []).map(stateFromConfig),
            orig: sc,
            savedName: sc.Name || '', // name on the server, for Run
            baseSig: '',
        };
        s.baseSig = JSON.stringify(serializeScene(s));
        return s;
    }

    // serializeScene writes ToggleTimeoutSeconds only when it is set.
    function serializeScene(s) {
        const out = { Name: s.name, Devices: s.devices.slice() };
        if (s.toggleTimeout > 0) out.ToggleTimeoutSeconds = s.toggleTimeout;
        out.States = s.states.map(function (st) {
            const o = { Name: st.name, Actions: serializeState(st) };
            if (st.schedules && st.schedules.length) o.Schedules = st.schedules.map(serializeEntry);
            return o;
        });
        if (s.disableHomekit) out.DisableHomekit = true;
        return out;
    }

    function sceneDirty(s) { return !s.orig || JSON.stringify(serializeScene(s)) !== s.baseSig; }

    function signature() {
        return JSON.stringify(S.scenes.map(serializeScene));
    }

    function isDirty() {
        if (!S.loaded) return false;
        return signature() !== S.baseline || JSON.stringify(S.config.Buttons || []) !== S.buttonsBaseline || locationDirty();
    }

    // ---------- targets ----------

    // targetsFor lists what a scene's steps may drive: every light, outlet and
    // color light, plus scenes defined earlier (SwKit builds scenes in order,
    // so a scene can only reference one that already exists). A null scene
    // means a new one, appended after every existing scene.
    function targetsFor(scene) {
        const cfg = S.config;
        const out = [];
        const known = new Set();
        (cfg.Lights || []).forEach(l => { out.push({ name: l.Name, type: 'light' }); known.add(l.Name); });
        (cfg.DimmableLights || []).forEach(l => { out.push({ name: l.Name, type: 'dimmable_light' }); known.add(l.Name); });
        (cfg.Outlets || []).forEach(o => { out.push({ name: o.Name, type: 'outlet' }); known.add(o.Name); });
        const savedScenes = new Set((cfg.Scenes || []).map(s => s.Name));
        (S.meta.output_device_names || []).forEach(function (n) {
            if (!known.has(n) && !savedScenes.has(n)) { out.push({ name: n, type: 'color_light' }); known.add(n); }
        });
        const idx = scene === null ? S.scenes.length : S.scenes.indexOf(scene);
        S.scenes.slice(0, Math.max(idx, 0)).forEach(s => out.push({ name: s.name, type: 'scene' }));
        return out;
    }

    function targetType(scene, name) {
        const t = targetsFor(scene).find(x => x.name === name);
        return t ? t.type : null;
    }

    // allDeviceNames lists every name a scene must not reuse, other than the
    // scenes themselves: output_device_names also lists the saved scenes,
    // which are checked against the working copy instead (they may have been
    // renamed or deleted in this session).
    function allDeviceNames() {
        const cfg = S.config, names = new Set();
        const savedScenes = new Set((cfg.Scenes || []).map(s => s.Name));
        ['Lights', 'DimmableLights', 'Outlets', 'Buttons'].forEach(k => (cfg[k] || []).forEach(d => names.add(d.Name)));
        (S.meta.output_device_names || []).forEach(n => { if (!savedScenes.has(n)) names.add(n); });
        return names;
    }

    // ---------- selection ----------

    function curScene() { return S.scenes.find(s => s.id === S.sel.scene) || null; }
    function curState() {
        const sc = curScene();
        return sc ? sc.states.find(st => st.id === S.sel.state) || null : null;
    }

    function selectScene(id) {
        S.sel.scene = id;
        const sc = curScene();
        S.sel.state = sc && sc.states.length ? sc.states[Math.min(1, sc.states.length - 1)].id : null;
        S.sel.device = null;
        S.sel.moment = null;
        try { history.replaceState(null, '', '/scenes' + (sc ? '?scene=' + encodeURIComponent(sc.name) : '')); } catch (e) { /* ignore */ }
    }

    // ---------- loading & saving ----------

    async function load(keep) {
        if (S.loading) return;
        S.loading = true;
        S.loadError = null;
        // "/scenes?new=1" (the Schema tab's "create a scene" link) opens the
        // New scene dialog once the config is loaded.
        const openNew = !keep && new URLSearchParams(location.search).get('new') === '1';
        try {
            const resp = await fetch('/api/config/edit', { cache: 'no-store' });
            const data = await resp.json().catch(() => ({}));
            if (!resp.ok) throw new Error((data.errors && data.errors.join('; ')) || 'HTTP ' + resp.status);
            // An open dialog holds the old scene objects; confirming it would
            // edit a detached copy.
            closeDialog();
            S.config = data.config;
            S.meta = data.meta || {};
            S.revision = data.revision || '';
            S.scenes = (S.config.Scenes || []).map(sceneFromConfig);
            S.baseline = signature();
            S.buttonsBaseline = JSON.stringify(S.config.Buttons || []);
            S.location = S.config.Location ? deepCopy(S.config.Location) : null;
            S.locationBaseline = JSON.stringify(S.location);
            S.loaded = true;
            S.conflict = false;
            S.saveErrors = [];

            // Restore the selection by name (ids change on reload).
            let want = keep ? keep.scene : null;
            if (!want) {
                const q = new URLSearchParams(location.search).get('scene');
                if (q) want = q;
            }
            const sc = S.scenes.find(s => s.name === want) || S.scenes[0];
            if (sc) {
                selectScene(sc.id);
                if (keep && keep.stateIdx !== undefined && sc.states[keep.stateIdx]) S.sel.state = sc.states[keep.stateIdx].id;
            } else {
                S.sel = { scene: null, state: null, device: null, moment: null };
            }
        } catch (e) {
            S.loadError = e.message;
        } finally {
            S.loading = false;
            renderAll();
            if (openNew && S.loaded) openNewSceneDialog();
        }
    }

    function buildPayload() {
        const cfg = deepCopy(S.config);
        cfg.Scenes = S.scenes.map(s => (sceneDirty(s) ? serializeScene(s) : deepCopy(s.orig)));
        if (S.location) cfg.Location = deepCopy(S.location); else delete cfg.Location;
        return { config: cfg, revision: S.revision };
    }

    async function save() {
        if (S.saving) return;
        const problems = localProblems();
        if (problems.length) {
            S.saveErrors = problems;
            renderAll();
            return;
        }
        S.saving = true;
        S.saveErrors = [];
        renderSaveBar();
        const sc = curScene(), st = curState();
        const keep = sc ? { scene: sc.name, stateIdx: sc.states.indexOf(st) } : null;
        try {
            const resp = await fetch('/api/config/edit', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify(buildPayload()),
            });
            const data = await resp.json().catch(() => ({}));
            if (resp.status === 409) {
                S.conflict = true;
                S.saveErrors = ['Someone else changed the configuration since you opened it. Reload to get their version; your unsaved scene changes will be lost.'];
            } else if (!resp.ok || !data.ok) {
                S.saveErrors = data.errors && data.errors.length ? data.errors : ['Save failed (HTTP ' + resp.status + ').'];
            } else {
                toast('Saved. swkit is reloading its config.');
                S.saving = false;
                // The save triggers a config reload; fetch the new revision.
                setTimeout(() => load(keep), 900);
                return;
            }
        } catch (e) {
            S.saveErrors = ["Couldn't reach swkit: " + e.message + '.'];
        }
        S.saving = false;
        renderAll();
    }

    // localProblems catches what the server would reject, before a round trip.
    function localProblems() {
        const out = [];
        const names = allDeviceNames();
        const seen = new Set();
        S.scenes.forEach(function (s) {
            const label = 'Scene "' + (s.name || '(unnamed)') + '"';
            if (!s.name.trim()) out.push('A scene has no name.');
            else if (s.name.indexOf(':') >= 0) out.push(label + ': names cannot contain ":".');
            else if (names.has(s.name) || seen.has(s.name)) out.push(label + ': another device or scene already uses this name.');
            seen.add(s.name);
            if (!Number.isInteger(s.toggleTimeout) || s.toggleTimeout < 0 || s.toggleTimeout > MAX_TIMEOUT_S) {
                out.push(label + ': the toggle timeout must be between 0 and 24 h, in whole seconds.');
            }
            if (!s.devices.length) out.push(label + ': add at least one device.');
            const devSeen = new Set();
            s.devices.forEach(function (d) {
                if (!String(d).trim()) { out.push(label + ': the device list has an empty name.'); return; }
                if (devSeen.has(d)) out.push(label + ': "' + d + '" is in the device list twice.');
                else if (!targetType(s, d)) out.push(label + ': "' + d + '" in the device list is not available (removed, renamed, this scene, or a scene defined later).');
                devSeen.add(d);
            });
            if (!s.states.length) out.push(label + ': a scene needs at least its first state ("Off").');
            const stNames = new Set();
            s.states.forEach(function (st) {
                if (!st.name.trim()) out.push(label + ': a state has no name.');
                else if (stNames.has(st.name)) out.push(label + ': two states are named "' + st.name + '".');
                stNames.add(st.name);
                const outside = new Set();
                (st.schedules || []).forEach(function (e) {
                    const p = parseAt(e.At);
                    if (p && p.kind !== 'clock' && !S.location) {
                        out.push(label + ', state "' + st.name + '": ' + describeAt(e.At).toLowerCase() + ' needs the controller’s location. Set it under Schedule → Location.');
                    }
                });
                st.moments.forEach(function (m) {
                    if (!m.power && !m.bri) return;
                    const t = targetType(s, m.device);
                    if (!t) out.push(label + ', state "' + st.name + '": "' + m.device + '" is not available (removed, renamed, or a scene defined later).');
                    else if (m.bri && t !== 'dimmable_light') out.push(label + ', state "' + st.name + '": "' + m.device + '" has no brightness control.');
                    if (s.devices.indexOf(m.device) < 0 && !outside.has(m.device)) {
                        outside.add(m.device);
                        out.push(label + ', state "' + st.name + '": "' + m.device + '" has steps but is not in the scene’s device list.');
                    }
                });
            });
        });
        return out;
    }

    async function runState(scene, stateIdx) {
        if (S.running) return;
        S.running = true;
        renderAll();
        try {
            const resp = await fetch('/api/scenes/run', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ scene: scene.savedName, state: stateIdx }),
            });
            const data = await resp.json().catch(() => ({}));
            if (resp.ok && data.ok) toast(scene.savedName + ': ' + scene.states[stateIdx].name + ' is running.');
            else toast("Couldn't run it: " + (data.error || 'HTTP ' + resp.status) + '.', 'error');
        } catch (e) {
            toast("Couldn't reach swkit: " + e.message + '.', 'error');
        } finally {
            S.running = false;
            renderAll();
        }
    }

    // ---------- edits ----------

    function changed() {
        renderAll();
    }

    function uniqueName(base, taken) {
        if (!taken.has(base)) return base;
        for (let i = 2; ; i++) if (!taken.has(base + ' ' + i)) return base + ' ' + i;
    }

    // sceneNameError checks a proposed scene name; except is the scene
    // being renamed (null for a new one).
    function sceneNameError(name, except) {
        if (!name) return 'Give the scene a name.';
        if (name.indexOf(':') >= 0) return 'Names cannot contain ":".';
        if (allDeviceNames().has(name) || S.scenes.some(x => x !== except && x.name === name)) return 'Another device or scene already uses this name.';
        return null;
    }

    function powerMoment(device, verb) {
        const m = newMoment(device, 0);
        m.power = verb;
        return m;
    }

    // addScene creates a scene: "Off" switches every picked device
    // off and "On" switches each on. A new scene is appended, so any earlier
    // scene is a valid device for it.
    function addScene(name, devices) {
        const s = {
            id: uid(), name: name, disableHomekit: false, devices: devices.slice(), toggleTimeout: 0,
            orig: null, savedName: null, baseSig: '',
            states: [
                { id: uid(), name: 'Off', moments: devices.map(d => powerMoment(d, 'off')), raw: [], schedules: [] },
                { id: uid(), name: 'On', moments: devices.map(d => powerMoment(d, 'on')), raw: [], schedules: [] },
            ],
        };
        S.scenes.push(s);
        selectScene(s.id);
        changed();
    }

    function duplicateScene(s) {
        const taken = allDeviceNames();
        S.scenes.forEach(x => taken.add(x.name));
        const copy = {
            id: uid(), name: uniqueName(s.name + ' copy', taken), disableHomekit: s.disableHomekit,
            devices: s.devices.slice(), toggleTimeout: s.toggleTimeout,
            orig: null, savedName: null, baseSig: '',
            states: s.states.map(st => ({
                id: uid(), name: st.name,
                moments: st.moments.map(m => Object.assign(deepCopy(m), { id: uid() })),
                raw: st.raw.map(r => ({ id: uid(), text: r.text, order: r.order })),
                origActions: st.origActions ? st.origActions.slice() : null, baseSer: st.baseSer,
                schedules: [], // never copied, see the header
            })),
        };
        S.scenes.push(copy);
        selectScene(copy.id);
        changed();
        if (s.states.some(st => st.schedules && st.schedules.length)) toast(NOT_COPIED_MSG);
    }

    // referencesTo lists button relations, other scenes' device lists and
    // other scenes' steps that target name.
    function referencesTo(name) {
        const refs = [];
        (S.config.Buttons || []).forEach(b => (b.ControlDevices || []).forEach(cd => {
            if (cd.DeviceName === name) refs.push('button "' + b.Name + '" (' + String(cd.EventType).replace(/_/g, ' ') + ')');
        }));
        S.scenes.forEach(function (s) {
            if (s.devices.indexOf(name) >= 0) refs.push('scene "' + s.name + '" (device list)');
            s.states.forEach(st => {
                if (st.moments.some(m => m.device === name)) refs.push('scene "' + s.name + '", state "' + st.name + '"');
            });
        });
        return refs;
    }

    function deleteScene(s) {
        const refs = referencesTo(s.name);
        const sched = [];
        s.states.forEach(st => (st.schedules || []).forEach(e => sched.push('"' + st.name + '": ' + describeEntry(e))));
        const msg = 'Delete the scene "' + s.name + '"?' +
            (refs.length ? '\n\nThese will stop controlling it:\n• ' + refs.join('\n• ') : '') +
            (sched.length ? '\n\nIts scheduled times will be deleted too:\n• ' + sched.join('\n• ') : '') +
            '\n\nNothing changes on swkit until you save.';
        if (!confirm(msg)) return;
        (S.config.Buttons || []).forEach(b => { b.ControlDevices = (b.ControlDevices || []).filter(cd => cd.DeviceName !== s.name); });
        S.scenes.forEach(function (x) {
            x.devices = x.devices.filter(d => d !== s.name);
            x.states.forEach(st => { st.moments = st.moments.filter(m => m.device !== s.name); });
        });
        S.scenes = S.scenes.filter(x => x !== s);
        if (S.scenes.length) selectScene(S.scenes[0].id); else S.sel = { scene: null, state: null, device: null, moment: null };
        changed();
    }

    function renameScene(s, name) {
        name = name.trim();
        if (name === s.name) return null;
        const err = sceneNameError(name, s);
        if (err) return err;
        const old = s.name;
        (S.config.Buttons || []).forEach(b => (b.ControlDevices || []).forEach(cd => { if (cd.DeviceName === old) cd.DeviceName = name; }));
        S.scenes.forEach(function (x) {
            x.devices = x.devices.map(d => (d === old ? name : d));
            x.states.forEach(st => st.moments.forEach(m => { if (m.device === old) m.device = name; }));
        });
        s.name = name;
        try { history.replaceState(null, '', '/scenes?scene=' + encodeURIComponent(name)); } catch (e) { /* ignore */ }
        return null;
    }

    // addState appends a state that starts as "on" for every scene device.
    function addState(s) {
        const taken = new Set(s.states.map(st => st.name));
        const moments = s.devices.map(d => powerMoment(d, 'on'));
        const st = { id: uid(), name: uniqueName('State ' + (s.states.length + 1), taken), moments: moments, raw: [], schedules: [] };
        s.states.push(st);
        S.sel.state = st.id;
        S.sel.device = null;
        changed();
        focusLater('#ss-state-name');
    }

    function duplicateState(s, st) {
        const taken = new Set(s.states.map(x => x.name));
        const copy = {
            id: uid(), name: uniqueName(st.name + ' copy', taken),
            moments: st.moments.map(m => Object.assign(deepCopy(m), { id: uid() })),
            raw: st.raw.map(r => ({ id: uid(), text: r.text, order: r.order })),
            origActions: st.origActions ? st.origActions.slice() : null, baseSer: st.baseSer,
            schedules: [], // never copied, see the header
        };
        s.states.splice(s.states.indexOf(st) + 1, 0, copy);
        S.sel.state = copy.id;
        changed();
        if (st.schedules && st.schedules.length) toast(NOT_COPIED_MSG);
    }

    function moveState(s, st, dir) {
        const i = s.states.indexOf(st), j = i + dir;
        if (j < 0 || j >= s.states.length) return;
        s.states[i] = s.states[j];
        s.states[j] = st;
        changed();
    }

    function deleteState(s, st) {
        const sched = st.schedules || [];
        if (st.moments.length || st.raw.length || sched.length) {
            const steps = st.moments.length + st.raw.length;
            if (!confirm('Delete the state "' + st.name + '"' + (steps ? ' and its ' + steps + ' step(s)?' : '?') +
                (sched.length ? '\n\nIts scheduled times will be deleted too:\n• ' + sched.map(describeEntry).join('\n• ') : ''))) return;
        }
        const i = s.states.indexOf(st);
        s.states.splice(i, 1);
        S.sel.state = s.states.length ? s.states[Math.max(0, i - 1)].id : null;
        S.sel.device = null;
        changed();
    }

    function includeDevice(st, t) {
        const m = newMoment(t.name, 0);
        m.power = 'on';
        st.moments.push(m);
        S.sel.device = t.name;
        S.sel.moment = m.id;
        changed();
    }

    function addLaterMoment(st, device) {
        const mine = st.moments.filter(m => m.device === device);
        const last = mine.reduce((a, m) => Math.max(a, m.delay), 0);
        const lastM = mine.find(m => m.delay === last);
        const m = newMoment(device, last > 0 ? last + 300000 : 300000);
        m.power = lastM && lastM.power === 'off' ? 'on' : 'off';
        st.moments.push(m);
        S.sel.moment = m.id;
        changed();
    }

    // removeDevice drops every step for device in this state (power,
    // brightness and later ones): "No change".
    function removeDevice(sc, st, device) {
        const later = st.moments.filter(m => m.device === device && m.delay > 0 && (m.power || m.bri)).length;
        if (later &&
            !confirm('Make "' + device + '" change nothing in "' + st.name + '"?\n\nThis also removes its ' + later + ' later step(s).')) return;
        st.moments = st.moments.filter(m => m.device !== device);
        S.sel.device = null;
        S.sel.moment = null;
        changed();
    }

    // addSceneDevices adds devices to a scene's list. Each one is
    // switched off in the first state ("Off"), appended after its existing
    // steps, and changes nothing in every other state.
    function addSceneDevices(s, names) {
        const off = s.states[0];
        names.forEach(function (d) {
            if (s.devices.indexOf(d) >= 0) return;
            s.devices.push(d);
            if (off && !off.moments.some(m => m.device === d && (m.power || m.bri))) off.moments.push(powerMoment(d, 'off'));
        });
        changed();
    }

    function removeSceneDevice(s, d) {
        const where = s.states.filter(st => st.moments.some(m => m.device === d && (m.power || m.bri))).map(st => st.name);
        const msg = 'Remove "' + d + '" from this scene?' +
            (where.length ? '\n\nIts steps in ' + where.map(n => '"' + n + '"').join(', ') + ' will be removed too.' : '') +
            '\n\nNothing changes on swkit until you save.';
        if (!confirm(msg)) return;
        s.devices = s.devices.filter(x => x !== d);
        s.states.forEach(st => { st.moments = st.moments.filter(m => m.device !== d); });
        if (S.sel.device === d) { S.sel.device = null; S.sel.moment = null; }
        changed();
    }

    function removeMoment(st, m) {
        st.moments = st.moments.filter(x => x !== m);
        if (!st.moments.some(x => x.device === m.device)) S.sel.device = null;
        changed();
    }

    function setDelay(m, ms) {
        ms = clamp(Math.round(ms), 0, MAX_DELAY_MS);
        if (ms === m.delay) return;
        m.delay = ms;
        m.delayRaw = null;
    }

    // ---------- summaries ----------

    function powerLabel(verb, type) {
        if (type === 'scene') return { on: 'Start', off: 'Off', toggle: 'Next state' }[verb];
        return { on: 'On', off: 'Off', toggle: 'Toggle' }[verb];
    }

    function briLabel(b) {
        if (!b) return '';
        if (b.verb === 'brightness') return b.level + '%';
        return (b.verb === 'brightness_up' ? '+' : '−') + b.level + '%';
    }

    function momentLabel(m, type) {
        const parts = [];
        if (m.power) parts.push(powerLabel(m.power, type));
        if (m.bri) parts.push(briLabel(m.bri));
        return parts.join(' · ') || '—';
    }

    function momentKind(m) {
        if (m.power === 'off') return 'off';
        if (m.power === 'toggle') return 'toggle';
        if (m.power === 'on') return 'on';
        if (m.bri) return m.bri.verb === 'brightness' ? 'on' : 'bri';
        return 'none';
    }

    function summaryNodes(scene, st) {
        if (!st.moments.some(m => m.power || m.bri) && !st.raw.length) {
            return [h('span', { class: 'ss-muted' }, 'No device changes in this state. Tap a device below to set what it does.')];
        }
        const groups = new Map();
        st.moments.slice().sort((a, b) => a.delay - b.delay || a.order - b.order).forEach(function (m) {
            if (!m.power && !m.bri) return;
            if (!groups.has(m.delay)) groups.set(m.delay, []);
            groups.get(m.delay).push(m);
        });
        const out = [];
        groups.forEach(function (ms, delay) {
            out.push(h('span', { class: 'ss-sum-when' + (delay ? ' later' : '') }, delay ? 'after ' + fmtDelayHuman(delay) : 'At start'));
            ms.forEach(function (m, i) {
                const t = targetType(scene, m.device);
                out.push(h('span', { class: 'ss-sum-item', 'data-kind': momentKind(m) },
                    h('b', null, m.device), ' ', momentLabel(m, t).toLowerCase() + (i < ms.length - 1 ? ',' : '')));
            });
        });
        if (st.raw.length) out.push(h('span', { class: 'ss-sum-when warn' }, st.raw.length + ' unrecognised'));
        return out;
    }

    // ---------- live state ----------

    function liveDevice(name) {
        if (!S.live || !S.live.devices) return null;
        return S.live.devices.find(d => d.name === name) || null;
    }

    function activeStateIndex(scene) {
        const d = liveDevice(scene.savedName);
        return d && d.type === 'scene' ? (d.scene_state_index || 0) : null;
    }

    // liveTarget finds a step target in the live data. Scene targets go by
    // the working copy's name, so a scene renamed in this session is looked
    // up under its saved name, and one not saved yet has no live state.
    function liveTarget(name) {
        const sc = S.scenes.find(s => s.name === name);
        if (sc) return sc.savedName ? liveDevice(sc.savedName) : null;
        return liveDevice(name);
    }

    // liveInfo says what a target is doing right now: now is on, off or
    // unknown (no poll yet, not running, not healthy, or its state could not
    // be read, in which case is_on means nothing and is never shown as
    // "off"); level is a dimmable light's brightness while it is on.
    function liveInfo(name) {
        const d = liveTarget(name);
        if (!d) return { now: 'unknown', text: S.live ? 'Unknown' : '…', level: null };
        if (d.is_faulty) return { now: 'unknown', text: 'Fault', level: null };
        if (d.is_healthy === false) return { now: 'unknown', text: 'Not responding', level: null };
        // A healthy device whose state read failed reports is_on: false; that
        // is not "Off".
        if (d.state_error) return { now: 'unknown', text: 'Unknown', level: null };
        if (d.type === 'scene') {
            const idx = d.scene_state_index || 0;
            const stName = stateLabel((d.scene_state_names || [])[idx], idx);
            return { now: idx ? 'on' : 'off', text: stName, level: null };
        }
        const level = d.is_on && d.type === 'dimmable_light' && d.brightness ? d.brightness : null;
        return { now: d.is_on ? 'on' : 'off', text: d.is_on ? (level !== null ? 'On · ' + level + '%' : 'On') : 'Off', level: level };
    }

    // paintPickTile writes a picker tile's live state in place.
    function paintPickTile(el) {
        const li = liveInfo(el.getAttribute('data-live-tile'));
        el.setAttribute('data-now', li.now);
        const txt = el.querySelector('.ss-ptile-now');
        if (txt && txt.textContent !== li.text) txt.textContent = li.text;
        const bar = el.querySelector('.ss-ptile-bar');
        if (bar) {
            bar.hidden = li.level === null;
            if (li.level !== null) bar.style.setProperty('--lvl', li.level + '%');
        }
    }

    // updateLive refreshes the live badges in the editor and in an open
    // dialog (dialogs live outside S.root, see openDialog).
    function updateLive() {
        const scopes = [S.root, S.dialog].filter(Boolean);
        const all = sel => scopes.reduce((acc, r) => acc.concat(Array.from(r.querySelectorAll(sel))), []);
        all('[data-live-scene]').forEach(function (el) {
            const sc = S.scenes.find(s => s.id === el.getAttribute('data-live-scene'));
            if (!sc) return;
            const idx = activeStateIndex(sc);
            const st = idx === null || sceneDirty(sc) ? null : sc.states[idx];
            el.textContent = st ? stateLabel(st.name, idx) : '';
            el.hidden = !st;
        });
        all('[data-live-state]').forEach(function (el) {
            const sc = curScene();
            const idx = sc ? activeStateIndex(sc) : null;
            el.hidden = !(sc && !sceneDirty(sc) && idx === parseInt(el.getAttribute('data-live-state'), 10));
        });
        all('[data-live-dev]').forEach(function (el) {
            const li = liveInfo(el.getAttribute('data-live-dev'));
            el.setAttribute('data-now', li.now);
            el.title = 'Now: ' + li.text;
        });
        all('[data-live-tile]').forEach(paintPickTile);
        updateLiveSchedule(all);
        if (S.dialog && S.dialog.ssLive) S.dialog.ssLive();
    }

    // ---------- rendering ----------

    function renderAll() {
        if (!S.root) return;
        const root = S.root;
        const scroll = root.querySelector('.ss-lanes') ? root.querySelector('.ss-lanes').scrollLeft : 0;
        root.textContent = '';

        if (!S.loaded) {
            root.appendChild(h('div', { class: 'ss-empty' },
                S.loadError ? h('div', null, h('b', null, "Couldn't load scenes. "), S.loadError, ' ', h('button', { class: 'ss-btn', onclick: () => load() }, 'Retry'))
                    : 'Loading scenes…'));
            return;
        }

        root.appendChild(renderTop());
        const body = h('div', { class: 'ss-body' });
        body.appendChild(renderRail());
        const sc = curScene();
        body.appendChild(sc ? renderEditor(sc) : renderNoScene());
        root.appendChild(body);
        root.appendChild(h('div', { id: 'ss-savebar-slot' }));
        renderSaveBar();
        updateLive();
        layoutTimeline();
        const lanes = root.querySelector('.ss-lanes');
        if (lanes) lanes.scrollLeft = scroll;
    }

    function renderTop() {
        return h('div', { class: 'ss-top' },
            h('div', null,
                h('h2', { class: 'ss-title' }, 'Scenes'),
                h('p', { class: 'ss-sub' }, 'Pick what each device does when a scene state starts, and when.')),
            h('button', { class: 'ss-btn primary', onclick: openNewSceneDialog }, icon('plus'), 'New scene'));
    }

    function renderRail() {
        const rail = h('nav', { class: 'ss-rail', 'aria-label': 'Scenes' });
        S.scenes.forEach(function (s) {
            const devs = new Set(s.devices);
            rail.appendChild(h('button', {
                class: 'ss-card' + (s.id === S.sel.scene ? ' sel' : ''),
                'aria-current': s.id === S.sel.scene ? 'true' : null,
                onclick: () => { selectScene(s.id); renderAll(); },
            },
                h('span', { class: 'ss-card-ico' }, icon('scene')),
                h('span', { class: 'ss-card-text' },
                    h('span', { class: 'ss-card-name' }, s.name || '(unnamed)', sceneDirty(s) ? h('span', { class: 'ss-dot', title: 'Unsaved changes' }) : null),
                    h('span', { class: 'ss-card-meta' }, s.states.length + ' states · ' + devs.size + (devs.size === 1 ? ' device' : ' devices'))),
                h('span', { class: 'ss-live', 'data-live-scene': s.id, hidden: true })));
        });
        if (!S.scenes.length) rail.appendChild(h('p', { class: 'ss-muted ss-rail-empty' }, 'No scenes yet.'));
        return rail;
    }

    function renderNoScene() {
        return h('section', { class: 'ss-main ss-welcome' },
            icon('scene', 'big'),
            h('h3', null, 'Create your first scene'),
            h('p', null, 'A scene switches several devices at once, like “Evening” or “Movie”. Each scene has states you cycle through; the first one is “Off”. Steps can wait, so a light can fade down later or switch itself off.'),
            h('button', { class: 'ss-btn primary', onclick: openNewSceneDialog }, icon('plus'), 'New scene'));
    }

    function renderEditor(sc) {
        const main = h('section', { class: 'ss-main', 'aria-label': 'Scene editor' });

        // Header: name + scene actions
        const nameErr = h('div', { class: 'ss-field-err', hidden: true });
        const nameInput = h('input', { id: 'ss-scene-name', class: 'ss-name', value: sc.name, 'aria-label': 'Scene name', autocomplete: 'off', spellcheck: 'false' });
        const commitName = function () {
            const err = renameScene(sc, nameInput.value);
            if (err) { nameErr.textContent = err; nameErr.hidden = false; return; }
            nameErr.hidden = true;
            if (nameInput.value.trim() !== nameInput.defaultValue) changed();
        };
        nameInput.addEventListener('blur', commitName);
        nameInput.addEventListener('keydown', e => { if (e.key === 'Enter') nameInput.blur(); if (e.key === 'Escape') { nameInput.value = sc.name; nameInput.blur(); } });
        nameInput.defaultValue = sc.name;

        const refs = referencesTo(sc.name).filter(r => r.indexOf('button') === 0);
        main.appendChild(h('header', { class: 'ss-head' },
            h('div', { class: 'ss-head-main' },
                nameInput, nameErr,
                h('div', { class: 'ss-head-meta' },
                    sc.orig ? null : h('span', { class: 'ss-pill new' }, 'New'),
                    refs.length ? h('span', null, 'Triggered by ' + refs.length + (refs.length === 1 ? ' button' : ' buttons')) : h('span', null, 'No button triggers it yet'))),
            h('div', { class: 'ss-head-actions' },
                h('button', { class: 'ss-btn ghost', title: 'Duplicate scene', onclick: () => duplicateScene(sc) }, icon('copy'), h('span', { class: 'ss-hide-sm' }, 'Duplicate')),
                h('button', { class: 'ss-btn ghost danger', title: 'Delete scene', onclick: () => deleteScene(sc) }, icon('trash'), h('span', { class: 'ss-hide-sm' }, 'Delete')))));

        main.appendChild(renderSceneOptions(sc));

        // State tabs
        const tabs = h('div', { class: 'ss-states', role: 'tablist', 'aria-label': 'States' });
        sc.states.forEach(function (st, i) {
            const n = st.moments.filter(m => m.power || m.bri).length;
            tabs.appendChild(h('button', {
                class: 'ss-state' + (st.id === S.sel.state ? ' sel' : ''),
                role: 'tab', 'aria-selected': st.id === S.sel.state ? 'true' : 'false',
                onclick: () => { S.sel.state = st.id; S.sel.device = null; S.sel.moment = null; renderAll(); },
            },
                i === 0 ? icon('off', 'sm') : h('span', { class: 'ss-state-idx' }, i),
                h('span', { class: 'ss-state-name' }, st.name || '(unnamed)'),
                h('span', { class: 'ss-state-count', title: n + (n === 1 ? ' device step' : ' device steps') }, n),
                st.schedules && st.schedules.length ? h('span', { class: 'ss-state-sched', title: st.schedules.length + (st.schedules.length === 1 ? ' scheduled time' : ' scheduled times') }, icon('clock', 'xs')) : null,
                h('span', { class: 'ss-live-dot', 'data-live-state': i, hidden: true, title: 'Active now' })));
        });
        tabs.appendChild(h('button', { class: 'ss-state add', onclick: () => addState(sc), 'aria-label': 'Add state' }, icon('plus', 'sm'), h('span', { class: 'ss-hide-sm' }, 'State')));
        main.appendChild(tabs);

        const st = curState();
        if (!st) {
            main.appendChild(h('p', { class: 'ss-muted ss-pad' }, 'This scene has no states. Add one to start.'));
            return main;
        }
        const stIdx = sc.states.indexOf(st);

        // State toolbar
        const stErr = h('div', { class: 'ss-field-err', hidden: true });
        const stName = h('input', { id: 'ss-state-name', class: 'ss-input', value: st.name, 'aria-label': 'State name', autocomplete: 'off' });
        stName.addEventListener('blur', function () {
            const v = stName.value.trim();
            if (v === st.name) { stErr.hidden = true; return; }
            if (!v) { stErr.textContent = 'Give the state a name.'; stErr.hidden = false; return; }
            if (sc.states.some(x => x !== st && x.name === v)) { stErr.textContent = 'Another state already has this name.'; stErr.hidden = false; return; }
            st.name = v;
            changed();
        });
        stName.addEventListener('keydown', e => { if (e.key === 'Enter') stName.blur(); });

        const dirty = sceneDirty(sc);
        const canRun = S.meta.scene_run && sc.savedName && !dirty;
        const runBtn = h('button', {
            class: 'ss-btn run', disabled: !canRun || S.running,
            title: !S.meta.scene_run ? 'Running scenes is not available on this server'
                : !sc.savedName ? 'Save the scene first, then try it'
                    : dirty ? 'Save your changes first; Run uses the saved scene' : 'Run this state on the real devices now',
            onclick: () => runState(sc, stIdx),
        }, icon('play'), S.running ? 'Running…' : 'Run');

        main.appendChild(h('div', { class: 'ss-statebar' },
            h('div', { class: 'ss-statebar-name' }, stName, stErr),
            h('div', { class: 'ss-statebar-actions' },
                h('button', { class: 'ss-icon-btn', title: 'Move earlier', 'aria-label': 'Move state earlier', disabled: stIdx === 0, onclick: () => moveState(sc, st, -1) }, icon('left')),
                h('button', { class: 'ss-icon-btn', title: 'Move later', 'aria-label': 'Move state later', disabled: stIdx === sc.states.length - 1, onclick: () => moveState(sc, st, 1) }, icon('right')),
                h('button', { class: 'ss-icon-btn', title: 'Duplicate state', 'aria-label': 'Duplicate state', onclick: () => duplicateState(sc, st) }, icon('copy')),
                h('button', { class: 'ss-icon-btn danger', title: 'Delete state', 'aria-label': 'Delete state', onclick: () => deleteState(sc, st) }, icon('trash')),
                runBtn)));

        if (stIdx === 0) {
            main.appendChild(h('div', { class: 'ss-hint' },
                icon('off', 'sm'),
                h('span', null, 'The first state is the scene’s “Off”: buttons and the control page switch to it to turn the scene off. New devices are switched off here; change it like any other state.')));
        } else if (sc.states.length < 2) {
            main.appendChild(h('div', { class: 'ss-hint warn' }, 'A scene needs at least two states (Off plus one more) to be switched on.'));
        }

        main.appendChild(h('div', { class: 'ss-summary', 'aria-label': 'Summary' }, summaryNodes(sc, st)));
        main.appendChild(renderSchedule(sc, st));

        const work = h('div', { class: 'ss-work' + (S.sel.device ? ' has-insp' : '') });
        const col = h('div', { class: 'ss-col' });
        col.appendChild(renderBoard(sc, st));
        col.appendChild(renderTimeline(sc, st));
        if (st.raw.length) col.appendChild(renderRaw(st));
        work.appendChild(col);
        work.appendChild(renderInspector(sc, st));
        main.appendChild(work);
        return main;
    }

    // renderSceneOptions is the scene-level settings strip: the device list
    // and the toggle timeout.
    function renderSceneOptions(sc) {
        const box = h('div', { class: 'ss-opts' });
        box.appendChild(h('div', { class: 'ss-opt' },
            h('div', { class: 'ss-opt-head' },
                h('span', { class: 'ss-label' }, 'Devices'),
                h('span', { class: 'ss-muted' }, sc.devices.length ? sc.devices.length + (sc.devices.length === 1 ? ' device' : ' devices') : '')),
            h('div', { class: 'ss-devchips' },
                sc.devices.map(function (d) {
                    const t = targetType(sc, d);
                    return h('span', { class: 'ss-devchip' + (t ? '' : ' warn'), title: t ? TYPE_LABEL[t] : 'Not available' },
                        icon(t || 'light', 'xs'),
                        h('span', { class: 'ss-devchip-name' }, d),
                        t ? h('span', { class: 'ss-now', 'data-live-dev': d }) : null,
                        h('button', { class: 'ss-devchip-x', 'aria-label': 'Remove ' + d + ' from this scene', title: 'Remove from scene', onclick: () => removeSceneDevice(sc, d) }, icon('close', 'xs')));
                }),
                h('button', { class: 'ss-btn small', onclick: () => openAddDevicesDialog(sc) }, icon('plus', 'sm'), 'Add devices')),
            sc.devices.length ? null : h('div', { class: 'ss-field-err' }, 'Add at least one device.')));
        box.appendChild(renderTimeout(sc));
        return box;
    }

    let customTimeoutFor = null; // scene id whose custom timeout input is open

    function renderTimeout(sc) {
        const v = sc.toggleTimeout;
        const offName = sc.states[0] ? stateLabel(sc.states[0].name, 0) : 'Off';
        const isCustom = customTimeoutFor === sc.id || TIMEOUT_PRESETS_S.indexOf(v) < 0;
        const set = function (sec) {
            customTimeoutFor = null;
            if (sec === sc.toggleTimeout) { renderAll(); return; }
            sc.toggleTimeout = sec;
            changed();
        };
        const chips = TIMEOUT_PRESETS_S.map(sec => h('button', {
            class: 'ss-chipbtn' + (!isCustom && v === sec ? ' on' : ''),
            'aria-pressed': !isCustom && v === sec ? 'true' : 'false',
            onclick: () => set(sec),
        }, sec ? fmtDelayHuman(sec * 1000) : 'Off'));
        chips.push(h('button', {
            class: 'ss-chipbtn' + (isCustom ? ' on' : ''), 'aria-pressed': isCustom ? 'true' : 'false',
            onclick: () => { customTimeoutFor = sc.id; renderAll(); focusLater('#ss-timeout-input'); },
        }, 'Custom'));
        const err = h('div', { class: 'ss-field-err', hidden: true });
        if (isCustom) {
            const input = h('input', {
                id: 'ss-timeout-input', class: 'ss-input ss-delay-input', value: v ? fmtDelayGo(v * 1000) : '',
                placeholder: 'e.g. 45m', 'aria-label': 'Custom toggle timeout', autocomplete: 'off',
            });
            input.addEventListener('blur', function () {
                const raw = input.value.trim();
                if (!raw) { if (v) set(0); return; }
                const ms = parseDelayInput(raw);
                if (ms === null) { err.textContent = 'Use a time like 45m, 1h30m.'; err.hidden = false; return; }
                if (ms % 1000) { err.textContent = 'Use whole seconds.'; err.hidden = false; return; }
                if (ms > MAX_TIMEOUT_S * 1000) { err.textContent = 'The longest timeout is 24 h.'; err.hidden = false; return; }
                err.hidden = true;
                // A value that matches a preset lights up that chip instead.
                if (TIMEOUT_PRESETS_S.indexOf(ms / 1000) >= 0) { set(ms / 1000); return; }
                if (ms / 1000 !== v) { sc.toggleTimeout = ms / 1000; changed(); }
            });
            input.addEventListener('keydown', e => { if (e.key === 'Enter') input.blur(); });
            chips.push(input);
        }
        return h('div', { class: 'ss-opt' },
            h('div', { class: 'ss-opt-head' }, h('span', { class: 'ss-label' }, 'Toggle timeout')),
            h('div', { class: 'ss-chips', role: 'group', 'aria-label': 'Toggle timeout' }, chips),
            err,
            h('p', { class: 'ss-muted' }, v
                ? 'Next tap returns to “' + offName + '” after ' + fmtDelayHuman(v * 1000) + ' without a change; sooner than that, it moves to the next state.'
                : 'Each tap moves to the next state, however long ago the last change was.'));
    }

    const GROUPS = [
        { title: 'Lights', types: ['light', 'dimmable_light', 'color_light'] },
        { title: 'Outlets', types: ['outlet'] },
        { title: 'Scenes', types: ['scene'] },
    ];

    function renderBoard(sc, st) {
        const board = h('section', { class: 'ss-board', 'aria-label': 'Devices' });
        board.appendChild(h('div', { class: 'ss-sec-head' },
            h('h3', null, 'In this state'),
            h('span', { class: 'ss-muted' }, 'Tap a device to set what it does')));
        // The board shows only the scene's own devices; ones that are not
        // available any more fall through to "Not available" below.
        const targets = sc.devices.map(d => ({ name: d, type: targetType(sc, d) })).filter(t => t.type);
        // Devices a step refers to but that no longer exist still get a tile.
        const missing = [];
        sc.devices.forEach(d => { if (!targets.some(t => t.name === d) && missing.indexOf(d) < 0) missing.push(d); });
        const outside = [];
        st.moments.forEach(function (m) {
            if (targets.some(t => t.name === m.device) || missing.indexOf(m.device) >= 0 || outside.indexOf(m.device) >= 0) return;
            if (targetType(sc, m.device)) outside.push(m.device); else missing.push(m.device);
        });

        GROUPS.forEach(function (g) {
            const list = targets.filter(t => g.types.indexOf(t.type) >= 0);
            if (!list.length) return;
            board.appendChild(h('div', { class: 'ss-group-title' }, g.title));
            board.appendChild(h('div', { class: 'ss-tiles' }, list.map(t => renderTile(sc, st, t))));
        });
        if (missing.length) {
            board.appendChild(h('div', { class: 'ss-group-title warn' }, 'Not available'));
            board.appendChild(h('div', { class: 'ss-tiles' }, missing.map(n => renderTile(sc, st, { name: n, type: 'missing' }))));
        }
        if (outside.length) {
            board.appendChild(h('div', { class: 'ss-group-title warn' }, 'Not in the scene’s device list'));
            board.appendChild(h('div', { class: 'ss-tiles' }, outside.map(n => renderTile(sc, st, { name: n, type: 'missing' }))));
        }
        if (!sc.devices.length) board.appendChild(h('p', { class: 'ss-muted' }, 'This scene has no devices yet. Add some above.'));
        return board;
    }

    function renderTile(sc, st, t) {
        const mine = st.moments.filter(m => m.device === t.name && (m.power || m.bri));
        const now = mine.filter(m => m.delay === 0);
        const later = mine.filter(m => m.delay > 0);
        const included = mine.length > 0;
        let fx = 'No change', kind = 'none', level = null;
        if (now.length) {
            fx = now.map(m => momentLabel(m, t.type)).join(' · ');
            kind = momentKind(now[0]);
            const b = now.find(m => m.bri && m.bri.verb === 'brightness');
            if (b) level = b.bri.level;
        } else if (later.length) {
            fx = 'Later';
            kind = 'later';
        }
        const sel = S.sel.device === t.name;
        const tile = h('button', {
            class: 'ss-tile' + (included ? ' in' : '') + (sel ? ' sel' : '') + (t.type === 'missing' ? ' missing' : ''),
            'data-kind': kind,
            'aria-pressed': included ? 'true' : 'false',
            'aria-label': t.name + ': ' + fx + (later.length ? ', ' + later.length + ' later step(s)' : ''),
            onclick: function () {
                if (t.type === 'missing') { S.sel.device = t.name; S.sel.moment = null; renderAll(); return; }
                if (!included) includeDevice(st, t);
                else { S.sel.device = t.name; S.sel.moment = (now[0] || later[0]).id; renderAll(); }
            },
        },
            h('span', { class: 'ss-tile-top' },
                icon(t.type === 'missing' ? 'light' : t.type),
                h('span', { class: 'ss-now', 'data-live-dev': t.name, title: '' })),
            h('span', { class: 'ss-tile-name' }, t.name),
            h('span', { class: 'ss-tile-fx' }, fx),
            later.length ? h('span', { class: 'ss-tile-later' }, icon('clock', 'xs'), later.length === 1 ? fmtDelayShort(later[0].delay) : later.length + '×') : null,
            level !== null ? h('span', { class: 'ss-tile-bar', style: { '--lvl': level + '%' } }) : null);
        return tile;
    }

    // ---------- timeline ----------

    function scaleMax(st) {
        const maxDelay = st.moments.reduce((a, m) => Math.max(a, m.delay), 0) / 1000;
        const want = Math.max(60, maxDelay * 1.35);
        const nice = TICK_S.find(t => t >= want);
        return nice || 86400;
    }

    function toFrac(sec, T) { return Math.log(1 + sec / SCALE_K) / Math.log(1 + T / SCALE_K); }
    function fromFrac(f, T) { return SCALE_K * (Math.pow(1 + T / SCALE_K, clamp(f, 0, 1)) - 1); }
    function snapSec(sec) {
        let best = SNAP_S[0];
        SNAP_S.forEach(s => { if (Math.abs(s - sec) < Math.abs(best - sec)) best = s; });
        return best;
    }

    function renderTimeline(sc, st) {
        const sec = h('section', { class: 'ss-timeline', 'aria-label': 'Timeline' });
        const devs = [];
        st.moments.slice().sort((a, b) => a.order - b.order).forEach(m => { if (devs.indexOf(m.device) < 0) devs.push(m.device); });
        const total = st.moments.reduce((a, m) => Math.max(a, m.delay), 0);
        sec.appendChild(h('div', { class: 'ss-sec-head' },
            h('h3', null, 'Timeline'),
            h('span', { class: 'ss-muted' }, !devs.length ? '' : total ? 'Runs for ' + fmtDelayHuman(total) + '. Drag a step to change when it happens.' : 'Everything happens at once. Add a later step from a device.')));
        if (!devs.length) {
            sec.appendChild(h('div', { class: 'ss-lanes-empty' }, 'Steps appear here on a time line once you add devices.'));
            return sec;
        }
        const T = scaleMax(st);
        const lanes = h('div', { class: 'ss-lanes', 'data-t': T });
        lanes.appendChild(h('div', { class: 'ss-lane ss-ruler' },
            h('span', { class: 'ss-lane-label' }),
            h('span', { class: 'ss-track', 'data-ruler': '1' })));
        devs.forEach(function (dev) {
            const t = targetType(sc, dev);
            const track = h('span', { class: 'ss-track' });
            st.moments.filter(m => m.device === dev).sort((a, b) => a.delay - b.delay).forEach(function (m, i) {
                track.appendChild(renderChip(sc, st, m, t, T, i));
            });
            lanes.appendChild(h('div', { class: 'ss-lane' + (S.sel.device === dev ? ' sel' : '') },
                h('button', { class: 'ss-lane-label', onclick: () => { S.sel.device = dev; S.sel.moment = null; renderAll(); } },
                    icon(t || 'light', 'xs'), h('span', null, dev)),
                track));
        });
        sec.appendChild(lanes);
        return sec;
    }

    function renderChip(sc, st, m, type, T, i) {
        const chip = h('button', {
            class: 'ss-chip' + (S.sel.moment === m.id ? ' sel' : ''),
            'data-kind': momentKind(m),
            'data-f': toFrac(m.delay / 1000, T),
            style: { zIndex: 2 + i },
            'aria-label': m.device + ': ' + momentLabel(m, type) + ', ' + (m.delay ? 'after ' + fmtDelayHuman(m.delay) : 'at start') + '. Drag or use arrow keys to change the time.',
        }, h('span', { class: 'ss-chip-label' }, momentLabel(m, type)), m.delay ? h('span', { class: 'ss-chip-time' }, fmtDelayShort(m.delay)) : null);

        let start = null;
        chip.addEventListener('pointerdown', function (e) {
            if (e.button !== 0) return;
            start = { x: e.clientX, moved: false, track: chip.parentElement.getBoundingClientRect() };
            chip.setPointerCapture(e.pointerId);
        });
        chip.addEventListener('pointermove', function (e) {
            if (!start) return;
            if (!start.moved && Math.abs(e.clientX - start.x) < 5) return;
            start.moved = true;
            chip.classList.add('dragging');
            const f = clamp((e.clientX - start.track.left - TRACK_PAD) / Math.max(start.track.width - 2 * TRACK_PAD, 1), 0, 1);
            const secs = snapSec(fromFrac(f, T));
            start.secs = secs;
            chip.dataset.f = toFrac(secs, T);
            placeChip(chip);
            const tl = chip.querySelector('.ss-chip-time') || chip.appendChild(h('span', { class: 'ss-chip-time' }));
            tl.textContent = secs ? fmtDelayShort(secs * 1000) : '0';
        });
        const end = function () {
            if (!start) return;
            const s = start;
            start = null;
            chip.classList.remove('dragging');
            if (s.moved && s.secs !== undefined) {
                setDelay(m, s.secs * 1000);
                S.sel.device = m.device;
                S.sel.moment = m.id;
                changed();
            } else {
                S.sel.device = m.device;
                S.sel.moment = m.id;
                renderAll();
            }
        };
        chip.addEventListener('pointerup', end);
        chip.addEventListener('pointercancel', function () { start = null; chip.classList.remove('dragging'); renderAll(); });
        chip.addEventListener('click', function (e) {
            if (e.detail !== 0) return; // pointer clicks are handled on pointerup
            S.sel.device = m.device;
            S.sel.moment = m.id;
            renderAll();
        });
        chip.addEventListener('keydown', function (e) {
            if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
            e.preventDefault();
            const cur = m.delay / 1000;
            let next;
            if (e.key === 'ArrowRight') next = SNAP_S.find(s => s > cur + 0.001);
            else next = SNAP_S.slice().reverse().find(s => s < cur - 0.001);
            if (next === undefined) return;
            setDelay(m, next * 1000);
            S.sel.device = m.device;
            S.sel.moment = m.id;
            changed();
            const again = S.root.querySelector('.ss-chip.sel');
            if (again) again.focus();
        });
        return chip;
    }

    // Chips are centred on their time; TRACK_PAD keeps the start and end of
    // the scale clear of the track edges. The ruler uses the same mapping.
    const TRACK_PAD = 26;
    function trackX(f, width) { return f * (width - 2 * TRACK_PAD) + TRACK_PAD; }
    function placeChip(chip) {
        const f = parseFloat(chip.dataset.f) || 0;
        const W = chip.parentElement.clientWidth, cw = chip.offsetWidth;
        chip.style.left = clamp(trackX(f, W) - cw / 2, 0, Math.max(W - cw, 0)) + 'px';
    }

    // layoutTimeline positions chips and draws ruler ticks once the lanes
    // are in the DOM, so it can thin ticks to the real track width.
    function layoutTimeline() {
        const lanes = S.root && S.root.querySelector('.ss-lanes');
        if (!lanes) return;
        lanes.querySelectorAll('.ss-chip').forEach(placeChip);
        const ruler = lanes.querySelector('[data-ruler]');
        const T = parseFloat(lanes.getAttribute('data-t'));
        const width = ruler.getBoundingClientRect().width;
        if (!width) return;
        ruler.textContent = '';
        let lastX = -1e9;
        TICK_S.filter(t => t <= T).forEach(function (t) {
            const x = trackX(toFrac(t, T), width);
            if (x - lastX < 46 && t !== T) return;
            lastX = x;
            ruler.appendChild(h('span', { class: 'ss-tick', style: { left: x + 'px' } }, t === 0 ? 'start' : fmtDelayShort(t * 1000)));
        });
    }

    function renderRaw(st) {
        const box = h('section', { class: 'ss-raw' });
        box.appendChild(h('div', { class: 'ss-sec-head' },
            h('h3', null, 'Unrecognised steps'),
            h('span', { class: 'ss-muted' }, 'Kept exactly as written. Fix or remove them.')));
        st.raw.forEach(function (r) {
            const input = h('input', { class: 'ss-input mono', value: r.text, 'aria-label': 'Step text' });
            input.addEventListener('blur', function () {
                if (input.value === r.text) return;
                const p = parseStep(input.value);
                if (p) {
                    st.raw = st.raw.filter(x => x !== r);
                    const m = newMoment(p.device, p.delay);
                    m.order = r.order; // the repaired step keeps its place in the list
                    m.delayRaw = p.delayRaw;
                    if (isBri(p.verb)) m.bri = { verb: p.verb, level: p.level }; else m.power = p.verb;
                    st.moments.push(m);
                } else {
                    r.text = input.value;
                }
                changed();
            });
            box.appendChild(h('div', { class: 'ss-raw-row' }, input,
                h('button', { class: 'ss-icon-btn danger', 'aria-label': 'Remove step', onclick: () => { st.raw = st.raw.filter(x => x !== r); changed(); } }, icon('trash'))));
        });
        return box;
    }

    // ---------- inspector ----------

    function renderInspector(sc, st) {
        const dev = S.sel.device;
        const insp = h('aside', { class: 'ss-insp' + (dev ? ' open' : ''), 'aria-label': 'Device steps' });
        if (!dev) {
            insp.appendChild(h('div', { class: 'ss-insp-empty' },
                icon('clock', 'big'),
                h('p', null, 'Select a device to choose what it does and when.'),
                h('p', { class: 'ss-muted' }, 'Steps can wait up to 24 hours, so a scene can dim lights later or switch them off on its own.')));
            return insp;
        }
        const type = targetType(sc, dev);
        const moments = st.moments.filter(m => m.device === dev).sort((a, b) => a.delay - b.delay || a.order - b.order);

        insp.appendChild(h('div', { class: 'ss-insp-head' },
            icon(type || 'light'),
            h('div', null,
                h('div', { class: 'ss-insp-title' }, dev),
                h('div', { class: 'ss-muted' }, type ? TYPE_LABEL[type] : 'Not available in this scene')),
            h('button', { class: 'ss-icon-btn', 'aria-label': 'Close', onclick: () => { S.sel.device = null; S.sel.moment = null; renderAll(); } }, icon('close'))));

        if (!type) {
            insp.appendChild(h('p', { class: 'ss-hint warn' }, 'This device no longer exists, was renamed, or is a scene defined after this one. Saving will fail until you remove its steps' +
                (sc.devices.indexOf(dev) >= 0 ? ' and remove it from the scene’s device list.' : '.')));
        } else if (sc.devices.indexOf(dev) < 0) {
            insp.appendChild(h('p', { class: 'ss-hint warn' }, 'This device is not in the scene’s device list. Add it to the list, or choose “No change in this state”.'));
        }

        moments.forEach(function (m) { insp.appendChild(renderMoment(sc, st, m, type)); });

        insp.appendChild(h('div', { class: 'ss-insp-foot' },
            type ? h('button', { class: 'ss-btn', onclick: () => addLaterMoment(st, dev) }, icon('clock', 'sm'), 'Add a later step') : null,
            h('button', { class: 'ss-btn ghost danger', onclick: () => removeDevice(sc, st, dev) }, 'No change in this state')));
        return insp;
    }

    function segmented(options, value, onPick, label) {
        return h('div', { class: 'ss-seg', role: 'radiogroup', 'aria-label': label },
            options.map(o => h('button', {
                class: 'ss-seg-btn' + (o.value === value ? ' on' : ''),
                role: 'radio', 'aria-checked': o.value === value ? 'true' : 'false',
                'data-kind': o.kind || '',
                onclick: () => onPick(o.value),
            }, o.label)));
    }

    function renderMoment(sc, st, m, type) {
        const card = h('div', { class: 'ss-moment' + (S.sel.moment === m.id ? ' sel' : ''), 'data-kind': momentKind(m) });

        // When
        const presetBtns = [h('button', {
            class: 'ss-chipbtn' + (m.delay === 0 ? ' on' : ''),
            onclick: () => { setDelay(m, 0); S.sel.moment = m.id; changed(); },
        }, 'At start')].concat(DELAY_PRESETS_S.map(s => h('button', {
            class: 'ss-chipbtn' + (m.delay === s * 1000 ? ' on' : ''),
            onclick: () => { setDelay(m, s * 1000); S.sel.moment = m.id; changed(); },
        }, fmtDelayShort(s * 1000))));
        const custom = h('input', {
            class: 'ss-input ss-delay-input', value: m.delay ? fmtDelayGo(m.delay) : '', placeholder: 'e.g. 1m30s',
            'aria-label': 'Custom delay', inputmode: 'text', autocomplete: 'off',
        });
        const delayErr = h('div', { class: 'ss-field-err', hidden: true });
        custom.addEventListener('blur', function () {
            const raw = custom.value.trim();
            if (!raw) { if (m.delay !== 0) { setDelay(m, 0); changed(); } return; }
            const ms = parseDelayInput(raw);
            if (ms === null) { delayErr.textContent = 'Use a time like 45s, 10m, 1h30m.'; delayErr.hidden = false; return; }
            if (ms > MAX_DELAY_MS) { delayErr.textContent = 'The longest wait is 24 h.'; delayErr.hidden = false; return; }
            delayErr.hidden = true;
            if (ms !== m.delay) { setDelay(m, ms); S.sel.moment = m.id; changed(); }
        });
        custom.addEventListener('keydown', e => { if (e.key === 'Enter') custom.blur(); });

        card.appendChild(h('div', { class: 'ss-moment-head' },
            h('span', { class: 'ss-moment-when' }, icon(m.delay ? 'clock' : 'play', 'xs'), m.delay ? 'After ' + fmtDelayHuman(m.delay) : 'At start'),
            h('button', { class: 'ss-icon-btn sm danger', 'aria-label': 'Remove this step', onclick: () => removeMoment(st, m) }, icon('trash'))));
        card.appendChild(h('div', { class: 'ss-row' }, h('span', { class: 'ss-label' }, 'When'),
            h('div', { class: 'ss-chips' }, presetBtns, custom), delayErr));

        // Power
        if (type) {
            const powerOpts = type === 'scene'
                ? [{ value: null, label: 'Leave' }, { value: 'on', label: 'Start', kind: 'on' }, { value: 'off', label: 'Off', kind: 'off' }, { value: 'toggle', label: 'Next state', kind: 'toggle' }]
                : [{ value: null, label: 'Leave' }, { value: 'on', label: 'On', kind: 'on' }, { value: 'off', label: 'Off', kind: 'off' }, { value: 'toggle', label: 'Toggle', kind: 'toggle' }];
            card.appendChild(h('div', { class: 'ss-row' }, h('span', { class: 'ss-label' }, type === 'scene' ? 'Scene' : 'Power'),
                segmented(powerOpts, m.power, function (v) {
                    m.power = v;
                    m.briFirst = null;
                    if (v === 'off' && m.bri && m.bri.verb !== 'brightness') m.bri = null;
                    S.sel.moment = m.id;
                    changed();
                }, 'Power')));
        }

        // Brightness (dimmable lights only)
        if (type === 'dimmable_light') {
            const cur = m.bri ? m.bri.verb : null;
            card.appendChild(h('div', { class: 'ss-row' }, h('span', { class: 'ss-label' }, 'Brightness'),
                segmented([
                    { value: null, label: 'Leave' },
                    { value: 'brightness', label: 'Set' },
                    { value: 'brightness_up', label: 'Brighter' },
                    { value: 'brightness_down', label: 'Dimmer' },
                ], cur, function (v) {
                    if (!v) m.bri = null;
                    else if (!m.bri) m.bri = { verb: v, level: v === 'brightness' ? 60 : 20 };
                    else { m.bri.verb = v; if (v === 'brightness' && m.bri.level < 5) m.bri.level = 60; }
                    m.briFirst = null;
                    S.sel.moment = m.id;
                    changed();
                }, 'Brightness')));
            if (m.bri) card.appendChild(renderLevel(m));
        }

        card.addEventListener('focusin', function () {
            if (S.sel.moment === m.id) return;
            S.sel.moment = m.id;
            S.root.querySelectorAll('.ss-moment.sel, .ss-chip.sel').forEach(el => el.classList.remove('sel'));
            card.classList.add('sel');
        });
        return card;
    }

    function renderLevel(m) {
        const abs = m.bri.verb === 'brightness';
        const max = abs ? 100 : 50;
        const val = h('output', { class: 'ss-level-val' }, briLabel(m.bri));
        const range = h('input', {
            type: 'range', class: 'ss-range', min: abs ? 1 : 1, max: max, step: 1, value: clamp(m.bri.level, 1, max),
            'aria-label': abs ? 'Brightness' : 'Change by',
        });
        range.style.setProperty('--pct', (clamp(m.bri.level, 1, max) / max * 100) + '%');
        range.addEventListener('input', function () {
            m.bri.level = parseInt(range.value, 10);
            val.textContent = briLabel(m.bri);
            range.style.setProperty('--pct', (m.bri.level / max * 100) + '%');
            // Keep the tile, chip and summary in step without rebuilding the slider.
            refreshTexts();
        });
        range.addEventListener('change', changed);
        const presets = (abs ? [10, 25, 50, 75, 100] : [5, 10, 20, 30, 50]).map(p => h('button', {
            class: 'ss-chipbtn' + (m.bri.level === p ? ' on' : ''),
            onclick: () => { m.bri.level = p; changed(); },
        }, (abs ? '' : m.bri.verb === 'brightness_up' ? '+' : '−') + p + '%'));
        return h('div', { class: 'ss-row' }, h('span', { class: 'ss-label' }, abs ? 'Level' : 'By'),
            h('div', { class: 'ss-level' }, range, val),
            h('div', { class: 'ss-chips' }, presets));
    }

    // refreshTexts updates labels that depend on a slider while it is being
    // dragged; a full render would replace the slider under the pointer.
    let refreshTimer = null;
    function refreshTexts() {
        clearTimeout(refreshTimer);
        refreshTimer = setTimeout(function () {
            const sc = curScene(), st = curState();
            if (!sc || !st) return;
            const sum = S.root.querySelector('.ss-summary');
            if (sum) { sum.textContent = ''; append(sum, summaryNodes(sc, st)); }
            renderSaveBar();
        }, 60);
    }

    // ---------- save bar & toasts ----------

    function renderSaveBar() {
        const slot = S.root && S.root.querySelector('#ss-savebar-slot');
        if (!slot) return;
        slot.textContent = '';
        const dirty = isDirty();
        if (!dirty && !S.saveErrors.length) return;
        const bar = h('div', { class: 'ss-savebar' + (S.saveErrors.length ? ' err' : '') });
        if (S.saveErrors.length) {
            bar.appendChild(h('div', { class: 'ss-save-errs' },
                h('b', null, S.conflict ? 'Not saved: the config changed elsewhere.' : 'Not saved. Fix these first:'),
                h('ul', null, S.saveErrors.map(e => h('li', null, e)))));
        }
        const deleted = (S.config.Scenes || []).filter(o => !S.scenes.some(s => s.orig === o)).length;
        const n = S.scenes.filter(sceneDirty).length + deleted;
        bar.appendChild(h('div', { class: 'ss-save-row' },
            h('span', { class: 'ss-save-msg' }, dirty ? (n > 1 ? n + ' scenes changed' : n === 0 && locationDirty() ? 'Location changed' : 'Unsaved changes') : ''),
            S.conflict
                ? h('button', { class: 'ss-btn primary', onclick: () => load() }, 'Reload')
                : [
                    h('button', { class: 'ss-btn ghost', disabled: S.saving || !dirty, onclick: discard }, 'Discard'),
                    h('button', { class: 'ss-btn primary', disabled: S.saving || !dirty, onclick: save }, S.saving ? 'Saving…' : 'Save & apply'),
                ]));
        slot.appendChild(bar);
    }

    function discard() {
        if (!confirm('Discard all unsaved scene changes?')) return;
        const sc = curScene();
        load(sc ? { scene: sc.orig ? sc.orig.Name : null, stateIdx: sc.states.indexOf(curState()) } : null);
    }

    let toastBox = null;
    function toast(msg, level) {
        if (!toastBox) {
            toastBox = h('div', { class: 'ss-toasts', role: 'status', 'aria-live': 'polite' });
            document.body.appendChild(toastBox);
        }
        const t = h('div', { class: 'ss-toast' + (level ? ' ' + level : '') }, msg);
        toastBox.appendChild(t);
        while (toastBox.children.length > 3) toastBox.firstChild.remove();
        setTimeout(() => { t.classList.add('out'); setTimeout(() => t.remove(), 300); }, level === 'error' ? 6000 : 3500);
    }

    function focusLater(sel) {
        setTimeout(function () {
            const el = S.root && S.root.querySelector(sel);
            if (el) { el.focus(); el.select && el.select(); }
        }, 0);
    }

    // ---------- dialogs ----------

    // openDialog shows a modal <dialog> outside the editor root, so a
    // renderAll underneath never destroys it. build(close) returns
    // { body, foot } nodes and optionally live(), run after each poll.
    function openDialog(title, build, opts) {
        closeDialog();
        const dlg = h('dialog', { class: 'ss-dlg' + (opts && opts.wide ? ' wide' : ''), 'aria-label': title });
        const close = function () { if (dlg.open) dlg.close(); };
        const parts = build(close);
        // updateLive calls this after each poll while the dialog is open.
        dlg.ssLive = parts.live || null;
        dlg.appendChild(h('div', { class: 'ss-dlg-head' },
            h('h3', null, title),
            h('button', { class: 'ss-icon-btn sm', 'aria-label': 'Close', onclick: close }, icon('close'))));
        dlg.appendChild(h('div', { class: 'ss-dlg-body' }, parts.body));
        dlg.appendChild(h('div', { class: 'ss-dlg-foot' }, parts.foot));
        dlg.addEventListener('close', function () { dlg.remove(); if (S.dialog === dlg) S.dialog = null; });
        // A click on the backdrop (the dialog element itself) closes it.
        dlg.addEventListener('click', function (e) { if (e.target === dlg) close(); });
        document.body.appendChild(dlg);
        S.dialog = dlg;
        dlg.showModal();
        return dlg;
    }

    function closeDialog() {
        if (S.dialog) { const d = S.dialog; S.dialog = null; if (d.open) d.close(); d.remove(); }
    }

    // devicePicker is a tile grid of targets, grouped like the board, in
    // the board's visual language: each tile shows what the device is doing
    // right now (kept current by updateLive while the dialog is open) and
    // toggles its selection on click, Enter or Space. picked() returns the
    // chosen names in list order; live() refreshes the quick actions after
    // a poll. A filter appears once there are more than a handful of
    // targets; selections hidden by it are kept.
    function devicePicker(targets, onChange) {
        const el = h('div', { class: 'ss-pick' });
        const items = [];
        const bar = h('div', { class: 'ss-pick-bar' });
        let filter = null;
        if (targets.length > 5) {
            filter = h('input', { class: 'ss-input ss-pick-filter', type: 'search', placeholder: 'Filter by name or type', 'aria-label': 'Filter devices', autocomplete: 'off', spellcheck: 'false' });
            filter.addEventListener('input', applyFilter);
            filter.addEventListener('keydown', function (e) {
                if (e.key === 'Enter') e.preventDefault();
                // Escape clears the filter first instead of closing the dialog.
                if (e.key === 'Escape' && filter.value) { e.preventDefault(); e.stopPropagation(); filter.value = ''; applyFilter(); }
            });
            bar.appendChild(filter);
        }
        const onCount = h('span', { class: 'ss-pick-count' });
        const onNow = h('button', { type: 'button', class: 'ss-btn small', onclick: selectOnNow }, icon('dimmable_light', 'sm'), 'Select the ones on now', onCount);
        const clear = h('button', { type: 'button', class: 'ss-btn small ghost', onclick: clearAll }, 'Clear');
        const status = h('span', { class: 'ss-pick-status', 'aria-live': 'polite' });
        bar.appendChild(h('div', { class: 'ss-pick-actions' }, onNow, clear, status));
        el.appendChild(bar);

        GROUPS.forEach(function (g) {
            const list = targets.filter(t => g.types.indexOf(t.type) >= 0);
            if (!list.length) return;
            const grid = h('div', { class: 'ss-tiles ss-pick-tiles', role: 'group', 'aria-label': g.title });
            const group = h('div', { class: 'ss-pick-group' }, h('div', { class: 'ss-group-title' }, g.title), grid);
            list.forEach(function (t) {
                const tile = h('button', {
                    type: 'button', class: 'ss-ptile', role: 'checkbox', 'aria-checked': 'false',
                    'data-live-tile': t.name, 'data-type': t.type,
                },
                    h('span', { class: 'ss-ptile-top' },
                        h('span', { class: 'ss-ptile-ico' }, icon(t.type)),
                        h('span', { class: 'ss-ptile-check', 'aria-hidden': 'true' }, icon('check', 'xs'))),
                    h('span', { class: 'ss-ptile-name' }, t.name),
                    h('span', { class: 'ss-ptile-type' }, TYPE_LABEL[t.type] || ''),
                    h('span', { class: 'ss-ptile-now' }),
                    t.type === 'dimmable_light' ? h('span', { class: 'ss-ptile-bar', hidden: true }) : null);
                const item = { t: t, tile: tile, group: group, on: false };
                tile.addEventListener('click', function () { setOn(item, !item.on); sync(); });
                paintPickTile(tile);
                items.push(item);
                grid.appendChild(tile);
            });
            el.appendChild(group);
        });
        const none = h('p', { class: 'ss-pick-none', hidden: true });
        el.appendChild(none);

        function setOn(item, on) {
            item.on = on;
            item.tile.setAttribute('aria-checked', on ? 'true' : 'false');
        }

        function matches(item, q) {
            return !q || item.t.name.toLowerCase().indexOf(q) >= 0 || (TYPE_LABEL[item.t.type] || '').toLowerCase().indexOf(q) >= 0;
        }

        function applyFilter() {
            const q = filter ? filter.value.trim().toLowerCase() : '';
            let shown = 0;
            items.forEach(function (it) { it.tile.hidden = !matches(it, q); if (!it.tile.hidden) shown++; });
            el.querySelectorAll('.ss-pick-group').forEach(g => { g.hidden = !g.querySelector('.ss-ptile:not([hidden])'); });
            none.hidden = shown > 0;
            none.textContent = shown ? '' : 'No devices match “' + filter.value.trim() + '”.';
            live();
        }

        // Quick actions use aria-disabled rather than disabled, so focus
        // stays on them after they become unavailable.
        function setAvail(btn, ok, why) {
            btn.setAttribute('aria-disabled', ok ? 'false' : 'true');
            btn.title = ok ? '' : why;
        }

        function live() {
            const lit = items.filter(it => liveInfo(it.t.name).now === 'on');
            onCount.textContent = lit.length ? String(lit.length) : '';
            onCount.hidden = !lit.length;
            setAvail(onNow, lit.some(it => !it.on), lit.length ? 'Everything on now is already selected' : 'Nothing here is on right now');
            const n = items.filter(it => it.on).length;
            setAvail(clear, n > 0, 'Nothing is selected');
            const hidden = items.filter(it => it.on && it.tile.hidden).length;
            status.textContent = hidden ? '+' + hidden + ' selected, hidden by the filter' : '';
        }

        function sync() {
            live();
            if (onChange) onChange();
        }

        function selectOnNow() {
            if (onNow.getAttribute('aria-disabled') === 'true') return;
            items.forEach(function (it) { if (liveInfo(it.t.name).now === 'on') setOn(it, true); });
            sync();
        }

        function clearAll() {
            if (clear.getAttribute('aria-disabled') === 'true') return;
            items.forEach(it => setOn(it, false));
            sync();
        }

        live();
        return { el: el, picked: () => items.filter(it => it.on).map(it => it.t.name), live: live };
    }

    function openNewSceneDialog() {
        const taken = allDeviceNames();
        S.scenes.forEach(s => taken.add(s.name));
        const targets = targetsFor(null);
        openDialog('New scene', function (close) {
            const name = h('input', { class: 'ss-input ss-dlg-name', value: uniqueName('New scene', taken), 'aria-label': 'Scene name', autocomplete: 'off', spellcheck: 'false' });
            const nameErr = h('div', { class: 'ss-field-err', hidden: true });
            const create = h('button', { class: 'ss-btn primary', disabled: true }, 'Create scene');
            const picker = devicePicker(targets, function () {
                const n = picker.picked().length;
                create.disabled = !n;
                create.textContent = n ? 'Create with ' + n + (n === 1 ? ' device' : ' devices') : 'Create scene';
            });
            const submit = function () {
                const devs = picker.picked();
                if (!devs.length) return;
                const err = sceneNameError(name.value.trim(), null);
                if (err) { nameErr.textContent = err; nameErr.hidden = false; name.focus(); return; }
                close();
                addScene(name.value.trim(), devs);
            };
            create.addEventListener('click', submit);
            name.addEventListener('keydown', e => { if (e.key === 'Enter') { e.preventDefault(); submit(); } });
            name.addEventListener('input', () => { nameErr.hidden = true; });
            setTimeout(() => { name.focus(); name.select(); }, 0);
            return {
                body: [
                    h('label', { class: 'ss-label' }, 'Name'), name, nameErr,
                    h('div', { class: 'ss-dlg-sec' },
                        h('span', { class: 'ss-label' }, 'Devices'),
                        h('p', { class: 'ss-muted' }, 'Pick what this scene switches. It starts with “Off” (all of them off) and “On” (all on); you can change both afterwards.')),
                    targets.length ? picker.el : h('p', { class: 'ss-hint warn' }, 'No lights or outlets are configured yet. Add them on the Schema tab first.'),
                ],
                foot: [h('button', { class: 'ss-btn ghost', onclick: close }, 'Cancel'), create],
                live: picker.live,
            };
        }, { wide: true });
    }

    function openAddDevicesDialog(sc) {
        const targets = targetsFor(sc).filter(t => sc.devices.indexOf(t.name) < 0);
        const off = sc.states[0] ? stateLabel(sc.states[0].name, 0) : 'Off';
        openDialog('Add devices to “' + sc.name + '”', function (close) {
            const add = h('button', { class: 'ss-btn primary', disabled: true }, 'Add');
            const picker = devicePicker(targets, function () {
                const n = picker.picked().length;
                add.disabled = !n;
                add.textContent = n ? 'Add ' + n + (n === 1 ? ' device' : ' devices') : 'Add';
            });
            add.addEventListener('click', function () {
                const devs = picker.picked();
                if (!devs.length) return;
                close();
                addSceneDevices(sc, devs);
            });
            return {
                body: targets.length
                    ? [h('p', { class: 'ss-muted' }, 'Each device is switched off in “' + off + '” and changes nothing in the other states until you set it.'), picker.el]
                    : [h('p', { class: 'ss-muted' }, 'Every available device is already in this scene.')],
                foot: [h('button', { class: 'ss-btn ghost', onclick: close }, targets.length ? 'Cancel' : 'Close'), targets.length ? add : null],
                live: picker.live,
            };
        }, { wide: targets.length > 0 });
    }

    // ---------- schedules (CHG-002) ----------
    //
    // Entries are kept in config form ({At, Days?, Date?, OnlyFromOff?}) in
    // list order, and one not edited here goes back exactly as loaded. The
    // forecast next to each entry comes from GET /api/schedule/preview, one
    // call per displayed entry (cached per query, refetched after a minute or
    // once its first time has passed), with the draft location while the
    // location is unsaved. The runtime next attempt of a saved scene comes
    // from the /api/state polls (schedule_next_*).

    const SUN_EVENTS = ['sunrise', 'sunset', 'dawn', 'dusk'];
    const SUN_LABEL = { sunrise: 'Sunrise', sunset: 'Sunset', dawn: 'Dawn', dusk: 'Dusk' };
    const WEEKDAYS = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'];
    const WD_JS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']; // Date#getUTCDay order
    const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
    const MAX_SUN_OFFSET_MS = 12 * 3600 * 1000; // app.MaxScheduleOffset
    const SUN_OFFSET_PRESETS_MIN = [15, 30, 45, 60, 90];
    const WEEKDAY_AFTER_MS = 18 * 3600 * 1000;  // show the weekday beyond this
    const FORECAST_TTL_MS = 60000;
    // A forecast is never fetched again sooner than this after its last
    // answer, whatever the clocks say (review finding 3).
    const FORECAST_MIN_REFRESH_MS = 30000;
    const NOT_COPIED_MSG = 'Scheduled times are not copied: the copy would switch at the same times. Add its own under Schedule.';

    function pad2(n) { return (n < 10 ? '0' : '') + n; }

    // stateLabel is how a scene state is named on screen: its name, or for
    // an unnamed state "State <n>" with n its 1-based position, the one rule
    // every surface uses (app.SceneStateLabel: API, TUI, agent tools; the
    // control page).
    function stateLabel(name, index) { return name || 'State ' + (index + 1); }

    function serializeEntry(e) {
        const out = { At: e.At };
        if (Array.isArray(e.Days)) out.Days = e.Days.slice();
        if (e.Date) out.Date = e.Date;
        if (e.OnlyFromOff) out.OnlyFromOff = true;
        return out;
    }

    // parseAt mirrors app.ParseScheduleAt: { kind: 'clock', hh, mm } or
    // { kind: <sun event>, offsetMs (signed) }; null when invalid.
    function parseAt(at) { return parseScheduleAt(at); }

    // parseScheduleAt accepts exactly what app.ParseScheduleAt accepts, with
    // the same value: Go's strings.TrimSpace and strings.ToLower, and the
    // offset in any time.ParseDuration form (".5h", "1800s", "90m",
    // "0.5h30m"; Go's integer and float64 arithmetic, overflow and
    // wrap-around included) that is whole minutes and at most 12 h. The
    // shared case table is app/testdata/schedule_at_cases.json (run against
    // this function under node by the server tests). Self-contained, so the
    // tests can extract it.
    function parseScheduleAt(at) {
        const SPACE = '\t\n\v\f\r \u0085   -     　';
        const TRIM = new RegExp('^[' + SPACE + ']+|[' + SPACE + ']+$', 'g');
        const MAX_OFFSET_NS = 12n * 3600n * 1000000000n; // app.MaxScheduleOffset
        const MINUTE_NS = 60000000000n;
        const LIMIT = 1n << 63n;
        // A Map, not an object literal: a unit such as "constructor" or
        // "__proto__" must not resolve to an inherited property.
        const UNITS = new Map([
            ['ns', 1n], ['us', 1000n], ['µs', 1000n], ['μs', 1000n],
            ['ms', 1000000n], ['s', 1000000000n], ['m', 60000000000n], ['h', 3600000000000n],
        ]);
        // strings.ToLower maps each rune on its own (simple case mapping);
        // String#toLowerCase applies the full mapping, which differs for
        // U+0130 (one rune "i" in Go, two in JavaScript) and the final sigma.
        const goLower = str => Array.from(str, ch => {
            if (ch === 'İ') return 'i';
            const l = ch.toLowerCase();
            return Array.from(l).length === 1 ? l : ch;
        }).join('');
        // time.ParseDuration for text without a leading sign: nanoseconds
        // as a BigInt, or null when Go rejects it.
        const parseDuration = function (str) {
            if (str === '0') return 0n;
            if (str === '') return null;
            let d = 0n;
            while (str !== '') {
                if (!(str[0] === '.' || (str[0] >= '0' && str[0] <= '9'))) return null;
                let v = 0n, i = 0;
                for (; i < str.length && str[i] >= '0' && str[i] <= '9'; i++) {
                    if (v > LIMIT / 10n) return null;
                    v = v * 10n + BigInt(str.charCodeAt(i) - 48);
                    if (v > LIMIT) return null;
                }
                const pre = i > 0;
                str = str.slice(i);
                let f = 0n, scale = 1, post = false;
                if (str !== '' && str[0] === '.') {
                    str = str.slice(1);
                    let j = 0, overflow = false;
                    for (; j < str.length && str[j] >= '0' && str[j] <= '9'; j++) {
                        if (overflow) continue;
                        if (f > (LIMIT - 1n) / 10n) { overflow = true; continue; }
                        const y = f * 10n + BigInt(str.charCodeAt(j) - 48);
                        if (y > LIMIT) { overflow = true; continue; }
                        f = y;
                        scale *= 10;
                    }
                    post = j > 0;
                    str = str.slice(j);
                }
                if (!pre && !post) return null;
                let k = 0;
                while (k < str.length && str[k] !== '.' && !(str[k] >= '0' && str[k] <= '9')) k++;
                if (k === 0) return null;
                const unit = UNITS.get(str.slice(0, k));
                str = str.slice(k);
                if (unit === undefined) return null;
                if (v > LIMIT / unit) return null;
                v *= unit;
                if (f > 0n) {
                    // Go: v += uint64(float64(f) * (float64(unit) / scale))
                    v += BigInt(Math.trunc(Number(f) * (Number(unit) / scale)));
                    if (v > LIMIT) return null;
                }
                d = BigInt.asUintN(64, d + v);
                if (d > LIMIT) return null;
            }
            return d > LIMIT - 1n ? null : d;
        };

        const v = goLower(String(at == null ? '' : at).replace(TRIM, ''));
        if (v === '') return null;
        if (v[0] >= '0' && v[0] <= '9') {
            const m = /^([0-9]{2}):([0-9]{2})$/.exec(v);
            if (!m) return null;
            const hh = parseInt(m[1], 10), mm = parseInt(m[2], 10);
            return hh < 24 && mm < 60 ? { kind: 'clock', hh: hh, mm: mm } : null;
        }
        for (const ev of ['sunrise', 'sunset', 'dawn', 'dusk']) {
            if (v.slice(0, ev.length) !== ev) continue;
            const rest = v.slice(ev.length);
            if (rest === '') return { kind: ev, offsetMs: 0 };
            const sign = rest[0];
            if (sign !== '+' && sign !== '-') return null;
            const durStr = rest.slice(1);
            if (durStr === '' || durStr[0] === '+' || durStr[0] === '-') return null;
            const ns = parseDuration(durStr);
            if (ns === null || ns > MAX_OFFSET_NS || ns % MINUTE_NS !== 0n) return null;
            const ms = Number(ns / 1000000n);
            return { kind: ev, offsetMs: sign === '-' && ms ? -ms : ms };
        }
        return null;
    }
    // end parseScheduleAt

    // parseScheduleDays accepts exactly what app.ParseScheduleDays accepts,
    // with the same days: each code trimmed as strings.TrimSpace does and
    // matched as strings.EqualFold does (simple case folding, so "ſun", with
    // U+017F, is Sunday), no repeats, and an empty list is an error. Returns
    // { every: true, wd: [] } for an absent list, { every: false, wd: [codes,
    // Monday first] }, or null when Go rejects the list. The shared case
    // table is app/testdata/schedule_filter_cases.json (run against this
    // function under node by the server tests). Self-contained, so the tests
    // can extract it.
    function parseScheduleDays(days) {
        const SPACE = '\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000';
        const TRIM = new RegExp('^[' + SPACE + ']+|[' + SPACE + ']+$', 'g');
        const CODES = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'];
        // unicode.SimpleFold orbits of the letters in the codes: ASCII case,
        // plus U+017F (long s) for s and U+212A (Kelvin sign) for k.
        const fold = ch => (ch === '\u017f' ? 's' : ch === '\u212a' ? 'k' : ch >= 'A' && ch <= 'Z' ? ch.toLowerCase() : ch);
        if (days === undefined || days === null) return { every: true, wd: [] };
        if (!Array.isArray(days) || days.length === 0) return null;
        const seen = new Set();
        for (const raw of days) {
            if (typeof raw !== 'string') return null;
            const code = Array.from(raw.replace(TRIM, ''), fold).join('');
            const found = CODES.find(c => c.toLowerCase() === code);
            if (!found || seen.has(found)) return null;
            seen.add(found);
        }
        return { every: false, wd: CODES.filter(c => seen.has(c)) };
    }
    // end parseScheduleDays

    // parseScheduleDate accepts exactly what app.ParseScheduleDate accepts:
    // { none: true } for no filter (blank after strings.TrimSpace), { y (null
    // = every year), m, d }, or null when Go rejects it. Shared case table:
    // app/testdata/schedule_filter_cases.json. Self-contained.
    function parseScheduleDate(str) {
        const SPACE = '\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000';
        const TRIM = new RegExp('^[' + SPACE + ']+|[' + SPACE + ']+$', 'g');
        if (str === undefined || str === null) return { none: true };
        if (typeof str !== 'string') return null;
        const v = str.replace(TRIM, '');
        if (v === '') return { none: true };
        let m = /^([0-9]{4})-([0-9]{2})-([0-9]{2})$/.exec(v), y = null, mo, d;
        if (m) { y = parseInt(m[1], 10); mo = parseInt(m[2], 10); d = parseInt(m[3], 10); if (y < 1) return null; }
        else if ((m = /^([0-9]{2})-([0-9]{2})$/.exec(v))) { mo = parseInt(m[1], 10); d = parseInt(m[2], 10); }
        else return null;
        if (mo < 1 || mo > 12 || d < 1) return null;
        // A yearly date is checked against a leap year so 02-29 passes.
        const t = new Date(0);
        t.setUTCFullYear(y === null ? 2000 : y, mo - 1, d);
        if (t.getUTCMonth() !== mo - 1 || t.getUTCDate() !== d) return null;
        return { y: y, m: mo, d: d };
    }
    // end parseScheduleDate

    // parseDateStr is parseScheduleDate for a date that must be set: null
    // when blank or invalid.
    function parseDateStr(str) {
        const r = parseScheduleDate(str);
        return r && !r.none ? r : null;
    }

    function weekdayOf(y, m, d) { return WD_JS[new Date(Date.UTC(y, m - 1, d)).getUTCDay()]; }

    function describeAt(at) {
        const p = parseAt(at);
        if (!p) return String(at);
        if (p.kind === 'clock') return pad2(p.hh) + ':' + pad2(p.mm);
        if (!p.offsetMs) return SUN_LABEL[p.kind];
        return fmtDelayHuman(Math.abs(p.offsetMs)) + (p.offsetMs < 0 ? ' before ' : ' after ') + p.kind;
    }

    function describeDays(e) {
        const d = parseScheduleDate(e.Date);
        if (!d) return 'on ' + e.Date;
        if (!d.none) {
            if (d.y === null) return 'every year on ' + d.d + ' ' + MONTHS[d.m - 1];
            return 'once, on ' + weekdayOf(d.y, d.m, d.d) + ' ' + d.d + ' ' + MONTHS[d.m - 1] + ' ' + d.y;
        }
        const days = parseScheduleDays(e.Days);
        if (!days) return 'on ' + (Array.isArray(e.Days) ? e.Days.join(', ') : String(e.Days));
        if (days.every) return 'every day';
        const set = days.wd;
        if (set.length === 7) return 'every day';
        if (set.join() === 'Mon,Tue,Wed,Thu,Fri') return 'on weekdays';
        if (set.join() === 'Sat,Sun') return 'at weekends';
        return 'on ' + set.join(', ');
    }

    function describeEntry(e) {
        return describeAt(e.At) + ', ' + describeDays(e) + (e.OnlyFromOff ? ', only from off' : '');
    }

    // fmtWall prints an RFC 3339 instant as the controller's wall time, from
    // the text (so a browser in another zone shows the controller's time):
    // "Mon 30 Nov, 15:42", with the year when it is not this year.
    function fmtWall(str) {
        const m = /^(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d)/.exec(str || '');
        if (!m) return String(str);
        const y = parseInt(m[1], 10), mo = parseInt(m[2], 10), d = parseInt(m[3], 10);
        return weekdayOf(y, mo, d) + ' ' + d + ' ' + MONTHS[mo - 1] + (y !== new Date().getFullYear() ? ' ' + y : '') + ', ' + m[4] + ':' + m[5];
    }

    // fmtNextShort is the runtime next change as the control page shows it:
    // "16:12", or "Mon 16:12" when more than 18 h away.
    function fmtNextShort(local, inMs) {
        const m = /^(\d{4})-(\d\d)-(\d\d)T(\d\d):(\d\d)/.exec(local || '');
        if (!m) return '';
        const t = m[4] + ':' + m[5];
        return inMs > WEEKDAY_AFTER_MS ? weekdayOf(parseInt(m[1], 10), parseInt(m[2], 10), parseInt(m[3], 10)) + ' ' + t : t;
    }

    function forecastNote(note, e) {
        const p = parseAt(e.At);
        const sun = p && p.kind !== 'clock' ? p.kind : null;
        switch (note) {
            case 'expired': return 'Expired: that date has passed';
            case 'no event on that date': return sun ? 'No ' + sun + ' on that date at this location' : 'That time does not exist on that date (clock change)';
            case 'none in the next 366 days': return sun ? 'No ' + sun + ' within a year at this location' : 'Not within a year';
            case 'none in the next 8 years': return 'Not within the next 8 years';
            case 'no location': return 'Needs the controller’s location';
            default: return note || 'No upcoming time';
        }
    }

    // ---------- location ----------

    function locationDirty() { return S.loaded && JSON.stringify(S.location) !== S.locationBaseline; }

    function fmtCoord(v, pos, neg) {
        return (Math.round(Math.abs(v) * 10000) / 10000) + '° ' + (v < 0 ? neg : pos);
    }

    function fmtLocation(l) {
        if (!l || typeof l.Latitude !== 'number' || typeof l.Longitude !== 'number') return 'not set';
        return fmtCoord(l.Latitude, 'N', 'S') + ', ' + fmtCoord(l.Longitude, 'E', 'W');
    }

    function hasLocation() { return !!(S.location && typeof S.location.Latitude === 'number' && typeof S.location.Longitude === 'number'); }

    // ---------- forecasts ----------

    const FC = new Map(); // cache key (see forecastKey) -> { at, pending, res, err, srvNow }

    // monoNow is a monotonic clock in ms (performance.now where available):
    // a forecast's age is measured on it, so a browser wall clock that is
    // wrong or stepped plays no part.
    function monoNow() {
        return typeof performance !== 'undefined' && performance.now ? performance.now() : Date.now();
    }

    // forecastQuery is the preview query for an entry, or null when the
    // answer is known locally (a sun time with no location at all).
    function forecastQuery(e) {
        const p = parseAt(e.At);
        if (p && p.kind !== 'clock' && !hasLocation()) return null;
        const q = new URLSearchParams();
        q.set('at', e.At);
        if (Array.isArray(e.Days)) q.set('days', e.Days.join(','));
        if (e.Date) q.set('date', e.Date);
        // The location this editor shows, saved or not, is always sent, so
        // the forecast is for that site even while the controller still
        // runs an older config (a save is applied by a reload that can lag
        // the config this editor loaded: review 2, finding 2). Only with no
        // location here does the server use the running config's.
        if (hasLocation()) {
            q.set('lat', String(S.location.Latitude));
            q.set('lon', String(S.location.Longitude));
        }
        return q.toString();
    }

    // forecastKey is the cache key of a query. A query with lat/lon names
    // its site; one without (no location in this editor) is answered from
    // the running config's, so its key carries the location the editor
    // last loaded.
    function forecastKey(query) {
        return /(^|&)lat=/.test(query) ? query : query + '#active=' + S.locationBaseline;
    }

    // needsFetch: never within FORECAST_MIN_REFRESH_MS of the last answer;
    // after FORECAST_TTL_MS; and when the first occurrence has passed by
    // the controller's clock, estimated as the "now" its answer carried
    // plus the time elapsed here since (never this browser's wall clock,
    // which may be ahead of the controller's).
    function needsFetch(ent) {
        if (!ent) return true;
        if (ent.pending) return false;
        const age = monoNow() - ent.at;
        if (age < FORECAST_MIN_REFRESH_MS) return false;
        if (age > FORECAST_TTL_MS) return true;
        const first = ent.res && ent.res.occurrences && ent.res.occurrences[0];
        if (!first || ent.srvNow === null) return false;
        return Date.parse(first) <= ent.srvNow + age;
    }

    async function fetchForecast(key, query) {
        const ent = FC.get(key) || { at: 0, res: null, err: null, srvNow: null };
        ent.pending = true;
        FC.set(key, ent);
        try {
            const resp = await fetch('/api/schedule/preview?' + query, { cache: 'no-store' });
            const data = await resp.json().catch(() => ({}));
            if (resp.ok) { ent.res = data; ent.err = null; }
            else { ent.res = null; ent.err = data.error || 'Preview failed (HTTP ' + resp.status + ').'; }
        } catch (err) {
            ent.res = null;
            ent.err = "Couldn't reach swkit for a preview.";
        }
        const srv = ent.res && ent.res.now ? Date.parse(ent.res.now) : NaN;
        ent.srvNow = isNaN(srv) ? null : srv;
        ent.pending = false;
        ent.done = true;
        ent.at = monoNow();
        paintForecasts();
    }

    // forecastView returns what to show for an entry: { tone, text, times }
    // (times: up to three formatted instants), fetching when needed.
    function forecastView(e) {
        const query = forecastQuery(e);
        if (query === null) return { tone: 'warn', text: 'Needs the controller’s location', times: [] };
        const key = forecastKey(query);
        let ent = FC.get(key);
        if (needsFetch(ent)) { fetchForecast(key, query); ent = FC.get(key); }
        if (!ent || !ent.done) return { tone: 'wait', text: 'Working out the next time…', times: [] };
        if (ent.err) return { tone: 'err', text: ent.err, times: [] };
        const occ = (ent.res && ent.res.occurrences) || [];
        if (!occ.length) return { tone: ent.res && ent.res.note === 'expired' ? 'muted' : 'warn', text: forecastNote(ent.res && ent.res.note, e), times: [] };
        return { tone: 'ok', text: 'Next: ' + fmtWall(occ[0]), times: occ.map(fmtWall), zone: ent.res.zone || '' };
    }

    function paintForecast(el) {
        if (!el.ssEntry) return;
        const v = forecastView(el.ssEntry);
        el.setAttribute('data-tone', v.tone);
        if (el.hasAttribute('data-fc-many')) {
            el.textContent = '';
            if (v.times.length) {
                append(el, h('ul', { class: 'ss-fc-list' }, v.times.map(t => h('li', null, t))));
                if (v.zone) append(el, h('span', { class: 'ss-muted' }, 'Times are the controller’s (' + v.zone + ').'));
            } else {
                el.textContent = v.text;
            }
            return;
        }
        if (el.textContent !== v.text) el.textContent = v.text;
    }

    function paintForecasts() {
        [S.root, S.dialog].filter(Boolean).forEach(r => r.querySelectorAll('[data-fc]').forEach(paintForecast));
    }

    // updateLiveSchedule refreshes, after each poll, the saved scene's
    // runtime next change, the scheduler status and the forecasts (which
    // refetch once stale).
    function updateLiveSchedule(all) {
        all('[data-live-sched]').forEach(function (el) {
            const sc = S.scenes.find(s => s.id === el.getAttribute('data-live-sched'));
            const d = sc && sc.savedName && !sceneDirty(sc) ? liveDevice(sc.savedName) : null;
            const ok = !!(d && d.schedule_next_local && d.schedule_next_state);
            el.hidden = !ok;
            if (ok) {
                const txt = 'Next scheduled change: ' + d.schedule_next_state + ' at ' + fmtNextShort(d.schedule_next_local, d.schedule_next_in_ms || 0);
                if (el.textContent !== txt) el.textContent = txt;
            }
        });
        all('[data-live-sched-status]').forEach(function (el) {
            const st = S.live && S.live.schedule_status;
            el.hidden = !st;
            if (st) el.textContent = 'Schedules: ' + st + '.' + (st.indexOf('clock') >= 0 ? ' Nothing is switched on schedule until the controller’s clock is right again.' : '');
        });
        paintForecasts();
    }

    function renderSchedule(sc, st) {
        const list = st.schedules || (st.schedules = []);
        const box = h('section', { class: 'ss-sched', 'aria-label': 'Schedule' });
        box.appendChild(h('div', { class: 'ss-sec-head' },
            h('h3', null, 'Schedule'),
            h('span', { class: 'ss-muted' }, list.length
                ? 'The scene switches to “' + stateLabel(st.name, sc.states.indexOf(st)) + '” on its own at these times.'
                : 'Switch the scene to “' + stateLabel(st.name, sc.states.indexOf(st)) + '” on its own at set times.')));
        box.appendChild(h('div', { class: 'ss-hint warn', 'data-live-sched-status': '1', hidden: true }));
        if (list.length) {
            const ul = h('ul', { class: 'ss-sched-list' });
            list.forEach(function (e, i) {
                const fc = h('span', { class: 'ss-sched-fc', 'data-fc': '1' });
                fc.ssEntry = e;
                ul.appendChild(h('li', { class: 'ss-sched-row' },
                    h('button', {
                        class: 'ss-sched-main', 'aria-label': 'Edit: ' + describeEntry(e),
                        onclick: () => openScheduleDialog(sc, st, i, null),
                    },
                        icon(parseAt(e.At) && parseAt(e.At).kind !== 'clock' ? 'dimmable_light' : 'clock', 'sm'),
                        h('span', { class: 'ss-sched-text' },
                            h('span', { class: 'ss-sched-what' }, describeAt(e.At), h('span', { class: 'ss-sched-days' }, ' · ' + describeDays(e)),
                                e.OnlyFromOff ? h('span', { class: 'ss-pill only' }, 'only from ' + (sc.states[0] ? stateLabel(sc.states[0].name, 0) : 'Off')) : null),
                            fc)),
                    h('button', {
                        class: 'ss-icon-btn sm danger', 'aria-label': 'Delete scheduled time ' + describeEntry(e), title: 'Delete',
                        onclick: () => { list.splice(i, 1); changed(); },
                    }, icon('trash'))));
            });
            box.appendChild(ul);
        }
        box.appendChild(h('div', { class: 'ss-sched-foot' },
            h('button', { class: 'ss-btn small', onclick: () => openScheduleDialog(sc, st, -1, null) }, icon('plus', 'sm'), list.length ? 'Add a time' : 'Add a scheduled time'),
            h('button', { class: 'ss-btn small ghost', title: 'Used for sunrise, sunset, dawn and dusk', onclick: () => openLocationDialog(null) },
                'Location: ' + fmtLocation(S.location), locationDirty() ? h('span', { class: 'ss-dot', title: 'Unsaved change' }) : null),
            h('span', { class: 'ss-muted ss-sched-live', 'data-live-sched': sc.id, hidden: true })));
        return box;
    }

    // ---------- schedule dialog ----------

    function todayStr() {
        const t = new Date();
        return t.getFullYear() + '-' + pad2(t.getMonth() + 1) + '-' + pad2(t.getDate());
    }

    // draftFromEntry turns an entry into the dialog's form state. The
    // offset is kept as the text shown in its field (offsetText), so what
    // is validated, previewed and saved is always what the field shows. An
    // At, Date or Days list the editor cannot decode in full is never
    // replaced by a default or by the part it could read: it is kept as
    // rawAt / rawDate / rawDays (mode 'raw' / days 'raw'), shown as
    // written, and Save stays disabled until a new value is chosen.
    // touched records which parts (at, days, date) the user has changed:
    // entryFromDraft sends the others back exactly as loaded.
    function draftFromEntry(e) {
        const today = todayStr();
        const d = {
            mode: 'clock', time: '18:00', dir: 'before', offsetText: '30m',
            days: 'every', wd: WEEKDAYS.slice(0, 5), dateKind: 'once', once: today,
            month: parseInt(today.slice(5, 7), 10), day: parseInt(today.slice(8, 10), 10),
            onlyFromOff: false, rawAt: null, rawDate: null, rawDays: null,
            orig: e || null, touched: { at: false, days: false, date: false },
        };
        if (!e) return d;
        const p = parseAt(e.At);
        if (p && p.kind === 'clock') { d.time = pad2(p.hh) + ':' + pad2(p.mm); }
        else if (p) {
            d.mode = p.kind;
            d.dir = p.offsetMs < 0 ? 'before' : p.offsetMs > 0 ? 'after' : 'at';
            if (p.offsetMs) d.offsetText = fmtDelayGo(Math.abs(p.offsetMs));
        } else {
            d.mode = 'raw';
            d.rawAt = String(e.At == null ? '' : e.At);
        }
        const dt = parseScheduleDate(e.Date);
        const dy = parseScheduleDays(e.Days);
        if (!dt) { d.days = 'raw'; d.rawDate = String(e.Date); }
        else if (!dy || (!dt.none && !dy.every)) { d.days = 'raw'; d.rawDays = JSON.stringify(e.Days === undefined ? null : e.Days); }
        else if (!dt.none) {
            d.days = 'date';
            if (dt.y === null) { d.dateKind = 'yearly'; d.month = dt.m; d.day = dt.d; }
            else { d.dateKind = 'once'; d.once = String(dt.y).padStart(4, '0') + '-' + pad2(dt.m) + '-' + pad2(dt.d); }
        } else if (!dy.every) {
            d.days = 'weekdays';
            d.wd = dy.wd;
        }
        d.onlyFromOff = !!e.OnlyFromOff;
        return d;
    }

    // parseOffsetInput reads the offset field: any duration the config
    // accepts (parseScheduleAt's offset grammar), or a bare number of
    // minutes. { ms } (positive) or { error }.
    function parseOffsetInput(text) {
        let t = String(text == null ? '' : text).trim();
        if (/^[0-9]+$/.test(t)) t += 'm';
        const p = t ? parseScheduleAt('sunset+' + t) : null;
        if (p && p.offsetMs > 0) return { ms: p.offsetMs };
        if (p) return { error: 'The offset must be at least 1 minute; choose “At” for no offset.' };
        const any = t ? parseGoDuration(t) : null;
        if (any !== null && any > MAX_SUN_OFFSET_MS) return { error: 'The offset can be at most 12 h.' };
        return { error: 'Use whole minutes, like 20m or 1h15m (at most 12 h).' };
    }

    // entryFromDraft builds the config entry, or { error, field } (field
    // 'offset' for a problem with the offset field). The dialog uses this
    // one result for its error, its preview and whether Save is enabled.
    function entryFromDraft(d) {
        const e = {};
        if (d.mode === 'raw') {
            return { error: 'The saved time “' + d.rawAt + '” cannot be edited here. Choose a time to replace it.' };
        } else if (d.mode === 'clock') {
            if (!/^\d\d:\d\d$/.test(d.time || '') || !parseAt(d.time)) return { error: 'Choose a time of day.' };
            e.At = d.time;
        } else {
            if (d.dir === 'at') e.At = d.mode;
            else {
                const off = parseOffsetInput(d.offsetText);
                if (off.error) return { error: off.error, field: 'offset' };
                e.At = d.mode + (d.dir === 'before' ? '-' : '+') + fmtDelayGo(off.ms);
            }
        }
        if (d.days === 'raw') {
            return { error: d.rawDate !== null
                ? 'The saved date “' + d.rawDate + '” cannot be edited here. Choose the days to replace it.'
                : 'The saved days ' + d.rawDays + ' cannot be edited here. Choose the days to replace them.' };
        }
        if (d.days === 'weekdays') {
            if (!d.wd.length) return { error: 'Pick at least one weekday.' };
            e.Days = WEEKDAYS.filter(w => d.wd.indexOf(w) >= 0);
        } else if (d.days === 'date') {
            const v = d.dateKind === 'once' ? d.once : pad2(d.month) + '-' + pad2(d.day);
            if (!parseDateStr(v) || (d.dateKind === 'once' && !/^\d{4}-\d\d-\d\d$/.test(v))) return { error: d.dateKind === 'once' ? 'Choose a date.' : 'There is no such day.' };
            e.Date = v;
        }
        if (d.onlyFromOff) e.OnlyFromOff = true;
        // A part the user has not changed goes back exactly as loaded (only
        // a decodable part gets here untouched), so editing, say, only the
        // guard never rewrites the time or the days.
        const o = d.orig;
        if (o) {
            if (!d.touched.at) e.At = o.At;
            if (!d.touched.days) { if (Array.isArray(o.Days)) e.Days = o.Days; else delete e.Days; }
            if (!d.touched.date) { if (o.Date) e.Date = o.Date; else delete e.Date; }
        }
        return { entry: serializeEntry(e) };
    }

    function sameTrigger(a, b) {
        const days = x => { const p = parseScheduleDays(x.Days); return p ? (p.every ? '*' : p.wd.join()) : 'raw:' + JSON.stringify(x.Days); };
        const date = x => { const p = parseScheduleDate(x.Date); return p ? (p.none ? '' : JSON.stringify(p)) : 'raw:' + x.Date; };
        const pa = parseAt(a.At), pb = parseAt(b.At);
        const at = (p, raw) => (p ? JSON.stringify(p) : String(raw).trim().toLowerCase());
        return at(pa, a.At) === at(pb, b.At) && days(a) === days(b) && date(a) === date(b);
    }

    // openScheduleDialog adds (idx -1) or edits the entry idx of state st.
    // draft carries the form across a detour to the Location dialog.
    function openScheduleDialog(sc, st, idx, draft) {
        const list = st.schedules || (st.schedules = []);
        const orig = idx >= 0 ? list[idx] : null;
        const d = draft || draftFromEntry(orig);
        const offName = sc.states[0] ? stateLabel(sc.states[0].name, 0) : 'Off';
        openDialog((orig ? 'Edit scheduled time' : 'Add a scheduled time') + ' for “' + stateLabel(st.name, sc.states.indexOf(st)) + '”', function (close) {
            // Every control is built once and refresh() updates it in place:
            // a control replaced while it is being pressed (say, by the
            // offset field's change on blur) would lose that press.
            const modeOpts = [{ value: 'clock', label: 'Clock' }].concat(SUN_EVENTS.map(ev => ({ value: ev, label: SUN_LABEL[ev] })));
            const modeSlot = segmented(modeOpts, d.mode, v => { if (v !== d.mode) d.touched.at = true; d.mode = v; refresh(); }, 'Time');
            const dirOpts = [{ value: 'before', label: 'Before' }, { value: 'at', label: 'At' }, { value: 'after', label: 'After' }];
            const dirSlot = segmented(dirOpts, d.dir, v => { if (v !== d.dir) d.touched.at = true; d.dir = v; refresh(); }, 'Offset');
            const daysOpts = [{ value: 'every', label: 'Every day' }, { value: 'weekdays', label: 'Weekdays' }, { value: 'date', label: 'Date' }];
            const daysSlot = segmented(daysOpts, d.days, v => { if (v !== d.days) { d.touched.days = true; d.touched.date = true; } d.days = v; refresh(); }, 'Days');
            const dateKindOpts = [{ value: 'once', label: 'Once' }, { value: 'yearly', label: 'Every year' }];
            const dateKindSlot = segmented(dateKindOpts, d.dateKind, v => { if (v !== d.dateKind) d.touched.date = true; d.dateKind = v; refresh(); }, 'Repeat');
            const syncSeg = (el, opts, value) => Array.from(el.children).forEach((b, i) => {
                const on = opts[i].value === value;
                b.classList.toggle('on', on);
                b.setAttribute('aria-checked', on ? 'true' : 'false');
            });
            const syncChip = (b, on) => { b.classList.toggle('on', on); b.setAttribute('aria-pressed', on ? 'true' : 'false'); };
            const wdBtns = WEEKDAYS.map(w => h('button', {
                class: 'ss-chipbtn', 'aria-pressed': 'false',
                onclick: () => { d.wd = d.wd.indexOf(w) >= 0 ? d.wd.filter(x => x !== w) : d.wd.concat([w]); d.touched.days = true; refresh(); },
            }, w));
            const wdSlot = h('div', { class: 'ss-chips', role: 'group', 'aria-label': 'Weekdays' }, wdBtns);
            const offBtns = SUN_OFFSET_PRESETS_MIN.map(mn => h('button', {
                class: 'ss-chipbtn', 'aria-pressed': 'false',
                onclick: () => { d.offsetText = fmtDelayGo(mn * 60000); d.touched.at = true; refresh(); },
            }, fmtDelayHuman(mn * 60000)));
            const offChips = h('div', { class: 'ss-chips' }, offBtns);
            const err = h('div', { class: 'ss-field-err', hidden: true });
            const code = h('code', { class: 'ss-code' });
            const preview = h('div', { class: 'ss-sched-preview', 'data-fc': '1', 'data-fc-many': '1' });
            const ok = h('button', { class: 'ss-btn primary' }, orig ? 'Save' : 'Add');

            const time = h('input', { class: 'ss-input', type: 'time', step: 60, value: d.time, 'aria-label': 'Time of day' });
            const setTime = () => { d.time = time.value.slice(0, 5); d.touched.at = true; refresh(); };
            time.addEventListener('change', setTime);
            time.addEventListener('input', setTime);

            // The field is the offset: every keystroke updates the draft, and
            // refresh() validates it, so the error, the preview and Save
            // always agree with what the field shows.
            const offIn = h('input', { class: 'ss-input ss-delay-input', value: d.offsetText, placeholder: 'e.g. 45m', 'aria-label': 'Offset', autocomplete: 'off' });
            const offErr = h('div', { class: 'ss-field-err', hidden: true });
            // change (on blur) and Enter commit what input already captured;
            // they only refresh when the value is new.
            const setOffset = () => { if (offIn.value === d.offsetText) return; d.offsetText = offIn.value; d.touched.at = true; refresh(); };
            offIn.addEventListener('input', setOffset);
            offIn.addEventListener('change', setOffset);
            offIn.addEventListener('keydown', e => { if (e.key === 'Enter') { e.preventDefault(); setOffset(); } });

            const rawRow = h('div', { class: 'ss-hint warn' });

            const locLine = h('div', { class: 'ss-sched-loc' });

            const once = h('input', { class: 'ss-input', type: 'date', value: d.once, 'aria-label': 'Date' });
            once.addEventListener('change', () => { d.once = once.value; d.touched.date = true; refresh(); });
            const month = h('select', { class: 'ss-input', 'aria-label': 'Month' }, MONTHS.map((m, i) => h('option', { value: i + 1, selected: d.month === i + 1 }, m)));
            const day = h('select', { class: 'ss-input', 'aria-label': 'Day' }, Array.from({ length: 31 }, (_, i) => h('option', { value: i + 1, selected: d.day === i + 1 }, i + 1)));
            month.addEventListener('change', () => { d.month = parseInt(month.value, 10); d.touched.date = true; refresh(); });
            day.addEventListener('change', () => { d.day = parseInt(day.value, 10); d.touched.date = true; refresh(); });

            const only = h('input', { type: 'checkbox', checked: d.onlyFromOff });
            only.addEventListener('change', () => { d.onlyFromOff = only.checked; refresh(); });

            const rawDateRow = h('div', { class: 'ss-hint warn' });
            const clockRow = h('div', { class: 'ss-row' }, time);
            const sunRow = h('div', { class: 'ss-row' }, dirSlot, h('div', { class: 'ss-sched-off' }, offChips, offIn), offErr, locLine);
            const onceRow = h('div', { class: 'ss-row' }, once);
            const yearlyRow = h('div', { class: 'ss-chips' }, day, month);
            const dateRow = h('div', { class: 'ss-row' }, dateKindSlot, onceRow, yearlyRow);

            let previewTimer = null;
            let locKey = null;
            function refresh() {
                syncSeg(modeSlot, modeOpts, d.mode);
                clockRow.hidden = d.mode !== 'clock';
                sunRow.hidden = d.mode === 'clock' || d.mode === 'raw';
                rawRow.hidden = d.mode !== 'raw';
                if (d.mode === 'raw' && !rawRow.firstChild) {
                    rawRow.replaceChildren(document.createTextNode('Saved as '), h('code', { class: 'ss-code' }, d.rawAt),
                        document.createTextNode(', which this editor cannot show. Choose Clock or a sun time above to replace it, or Cancel to keep it.'));
                }
                if (d.mode !== 'clock' && d.mode !== 'raw') {
                    syncSeg(dirSlot, dirOpts, d.dir);
                    const atLabel = 'At ' + d.mode;
                    if (dirSlot.children[1].textContent !== atLabel) dirSlot.children[1].textContent = atLabel;
                    offChips.parentElement.hidden = d.dir === 'at';
                    const curOff = parseOffsetInput(d.offsetText).ms;
                    offBtns.forEach((b, i) => syncChip(b, curOff === SUN_OFFSET_PRESETS_MIN[i] * 60000));
                    if (offIn.value !== d.offsetText) offIn.value = d.offsetText;
                    const key = hasLocation() ? fmtLocation(S.location) : '';
                    if (key !== locKey) {
                        locKey = key;
                        locLine.replaceChildren(hasLocation()
                            ? h('span', { class: 'ss-muted' }, 'At the controller’s location, ' + fmtLocation(S.location) + '. ',
                                h('button', { class: 'ss-link', onclick: toLocation }, 'Change'))
                            : h('span', { class: 'ss-hint warn' }, 'Sun times need the controller’s location. ',
                                h('button', { class: 'ss-btn small', onclick: toLocation }, 'Set the location')));
                    }
                }
                rawDateRow.hidden = d.days !== 'raw';
                if (d.days === 'raw' && !rawDateRow.firstChild) {
                    rawDateRow.replaceChildren(document.createTextNode(d.rawDate !== null ? 'Saved date ' : 'Saved days '),
                        h('code', { class: 'ss-code' }, d.rawDate !== null ? d.rawDate : d.rawDays),
                        document.createTextNode(' cannot be shown here. Choose the days above to replace ' + (d.rawDate !== null ? 'it' : 'them') + ', or Cancel to keep ' + (d.rawDate !== null ? 'it' : 'them') + '.'));
                }
                syncSeg(daysSlot, daysOpts, d.days);
                wdSlot.hidden = d.days !== 'weekdays';
                wdBtns.forEach((b, i) => syncChip(b, d.wd.indexOf(WEEKDAYS[i]) >= 0));
                dateRow.hidden = d.days !== 'date';
                syncSeg(dateKindSlot, dateKindOpts, d.dateKind);
                onceRow.hidden = d.dateKind !== 'once';
                yearlyRow.hidden = d.dateKind !== 'yearly';

                const res = entryFromDraft(d);
                let problem = res.error || null;
                if (!problem && list.some((x, i) => i !== idx && sameTrigger(x, res.entry))) {
                    problem = 'This state already has a scheduled time with the same time and days.';
                }
                const offProblem = res.field === 'offset' && !sunRow.hidden;
                offErr.textContent = offProblem ? problem : '';
                offErr.hidden = !offProblem;
                err.textContent = problem && !offProblem ? problem : '';
                err.hidden = !problem || offProblem;
                ok.disabled = !!problem;
                code.textContent = res.entry ? JSON.stringify(res.entry) : '';
                clearTimeout(previewTimer);
                if (res.entry && !res.error) {
                    previewTimer = setTimeout(function () { preview.ssEntry = res.entry; paintForecast(preview); }, 250);
                } else {
                    preview.removeAttribute('data-tone');
                    preview.textContent = '';
                    preview.ssEntry = null;
                }
            }
            // The dialog's own previews are painted by paintForecasts too.
            preview.ssEntry = null;

            function toLocation() {
                openLocationDialog(function () { if (S.scenes.indexOf(sc) >= 0 && sc.states.indexOf(st) >= 0) openScheduleDialog(sc, st, idx, d); });
            }

            ok.addEventListener('click', function () {
                // Commit what the fields show, validated once more.
                if (d.mode !== 'clock' && d.mode !== 'raw' && offIn.value !== d.offsetText) { d.offsetText = offIn.value; d.touched.at = true; }
                refresh();
                const res = entryFromDraft(d);
                if (res.error || ok.disabled) return;
                if (orig) {
                    // An entry saved unchanged stays the loaded object (also
                    // when its At is written in another accepted form, such
                    // as "sunset+.5h").
                    const same = sameTrigger(orig, res.entry) && !!orig.OnlyFromOff === !!res.entry.OnlyFromOff;
                    if (!same) list[idx] = res.entry;
                } else {
                    list.push(res.entry);
                }
                close();
                changed();
            });
            const del = orig ? h('button', {
                class: 'ss-btn ghost danger', onclick: () => { list.splice(idx, 1); close(); changed(); },
            }, icon('trash', 'sm'), 'Delete') : null;

            refresh();
            return {
                body: [
                    h('div', { class: 'ss-dlg-sec' }, h('span', { class: 'ss-label' }, 'Time'), modeSlot, rawRow, clockRow, sunRow),
                    h('div', { class: 'ss-dlg-sec' }, h('span', { class: 'ss-label' }, 'Days'), daysSlot, rawDateRow, wdSlot, dateRow),
                    h('label', { class: 'ss-check' }, only,
                        h('span', null, h('b', null, 'Only when the scene is off'),
                            h('span', { class: 'ss-muted' }, 'Skip this time unless “' + offName + '” is the active state then.'))),
                    h('div', { class: 'ss-dlg-sec' }, h('span', { class: 'ss-label' }, 'Next times'), preview,
                        h('span', { class: 'ss-muted' }, 'Saved as ', code)),
                    err,
                ],
                foot: [del, h('span', { class: 'ss-dlg-gap' }), h('button', { class: 'ss-btn ghost', onclick: close }, 'Cancel'), ok],
            };
        });
    }

    // openLocationDialog edits the controller's location (Location in the
    // config). after, when given, runs once the dialog closes, however it
    // closes (it returns to the schedule dialog it was opened from).
    function openLocationDialog(after) {
        const dlg = openDialog('Controller location', function (close) {
            const cur = hasLocation() ? S.location : null;
            const lat = h('input', { class: 'ss-input', inputmode: 'decimal', value: cur ? String(cur.Latitude) : '', placeholder: 'e.g. 52.2297', 'aria-label': 'Latitude', autocomplete: 'off' });
            const lon = h('input', { class: 'ss-input', inputmode: 'decimal', value: cur ? String(cur.Longitude) : '', placeholder: 'e.g. 21.0122', 'aria-label': 'Longitude', autocomplete: 'off' });
            const err = h('div', { class: 'ss-field-err', hidden: true });
            const coord = function (input, lim) {
                const t = input.value.trim().replace(',', '.');
                if (!/^[+-]?\d+(\.\d+)?$/.test(t)) return null;
                const v = parseFloat(t);
                return Math.abs(v) <= lim ? v : null;
            };
            const submit = function () {
                const la = coord(lat, 90), lo = coord(lon, 180);
                if (la === null) { err.textContent = 'Latitude: a number from -90 (south) to 90 (north).'; err.hidden = false; lat.focus(); return; }
                if (lo === null) { err.textContent = 'Longitude: a number from -180 (west) to 180 (east).'; err.hidden = false; lon.focus(); return; }
                S.location = { Latitude: la, Longitude: lo };
                close();
                changed();
            };
            [lat, lon].forEach(i => i.addEventListener('keydown', e => { if (e.key === 'Enter') { e.preventDefault(); submit(); } }));
            setTimeout(() => lat.focus(), 0);
            const remove = cur ? h('button', {
                class: 'ss-btn ghost danger',
                onclick: () => { S.location = null; close(); changed(); },
            }, 'Remove location') : null;
            return {
                body: [
                    h('p', { class: 'ss-muted' }, 'Where the controller is, for sunrise, sunset, dawn and dusk. North and east are positive; Warsaw is 52.2297, 21.0122. Two decimals (about 1 km) are plenty.'),
                    h('div', { class: 'ss-loc-grid' },
                        h('label', { class: 'ss-label' }, 'Latitude', lat),
                        h('label', { class: 'ss-label' }, 'Longitude', lon)),
                    err,
                    h('p', { class: 'ss-muted' }, 'Nothing changes on swkit until you save.'),
                ],
                foot: [remove, h('span', { class: 'ss-dlg-gap' }), h('button', { class: 'ss-btn ghost', onclick: close }, 'Cancel'),
                    h('button', { class: 'ss-btn primary', onclick: submit }, 'Use this location')],
            };
        });
        if (after) {
            let done = false;
            dlg.addEventListener('close', function () { if (!done) { done = true; setTimeout(after, 0); } });
        }
    }

    // ---------- page lifecycle (called by app.js) ----------

    function mount() {
        const page = document.getElementById('page-content');
        if (!page) return false;
        if (S.root && page.contains(S.root)) return true;
        page.textContent = '';
        S.root = h('div', { class: 'ss' });
        page.appendChild(S.root);
        renderAll();
        return true;
    }

    let resizeTimer = null;
    window.addEventListener('resize', function () {
        clearTimeout(resizeTimer);
        resizeTimer = setTimeout(function () { if (S.root && document.contains(S.root)) layoutTimeline(); }, 120);
    });
    window.addEventListener('beforeunload', function (e) {
        if (S.root && document.contains(S.root) && isDirty()) { e.preventDefault(); e.returnValue = ''; }
    });

    window.swkitScenes = {
        // render is called on every /api/state poll while /scenes is open. It
        // never rebuilds the editor; it only refreshes the live badges.
        render: function (state) {
            S.live = state;
            if (!mount()) return;
            if (!S.loaded && !S.loading && !S.loadError) load();
            else updateLive();
        },
        hasUnsavedChanges: isDirty,
        discardSilently: function () {
            S.loaded = false;
            S.scenes = [];
            S.location = null;
            S.locationBaseline = 'null';
            S.root = null;
            S.saveErrors = [];
            S.sel = { scene: null, state: null, device: null, moment: null };
            closeDialog();
        },
    };
})();
