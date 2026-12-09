# Tests for src/model.py: the command / confirmation state machine.
# Runs on CPython and on the MicroPython unix port:
#   python3 sim/test_model.py
#   MICROPYPATH=.frozen:src micropython sim/test_model.py
import sys

sys.path.insert(0, "src")

try:
    import asyncio
except ImportError:
    import uasyncio as asyncio

import model as M

clock = [100000]
M.ticks_ms = lambda: clock[0]
M.ticks_diff = lambda a, b: a - b
M.ticks_add = lambda a, b: a + b


def advance(ms):
    clock[0] += ms


class FakeClient:
    def __init__(self):
        self.sent = []          # (path, body)
        self.gate = None        # Event: when set, posts are held until it fires
        self.fail = None
        self.in_flight = 0
        self.max_in_flight = 0
        self.reply = None       # fn(path, n) -> dict, n = number of posts so far

    async def post(self, path, body=None, timeout=8.0):
        self.in_flight += 1
        self.max_in_flight = max(self.max_in_flight, self.in_flight)
        try:
            if self.gate is not None:
                await self.gate.wait()
            await asyncio.sleep(0)
            if self.fail:
                raise self.fail
            self.sent.append((path, body))
            return self.reply(path, len(self.sent)) if self.reply else {}
        finally:
            self.in_flight -= 1

    async def get(self, path, timeout=5.0):
        return []


def dev(index=0, **kw):
    d = {"index": index, "name": "Lamp %d" % index, "type": "light", "is_on": False, "is_healthy": True,
         "controllable": True, "has_brightness": False, "brightness": 0}
    d.update(kw)
    return d


def setup(*devs):
    toasts = []
    c = FakeClient()
    m = M.Model(c, lambda msg, level=None: toasts.append((level, msg)))
    m.apply_snapshot([dict(d) for d in devs], clock[0])
    return m, c, toasts


async def settle():
    for _ in range(10):
        await asyncio.sleep(0)


async def test_set_waits_for_confirmation():
    m, c, _ = setup(dev())
    m.tap(m.devices[0])
    v = m.view(m.devices[0])
    assert v.on and v.sync == "sending", (v.on, v.sync)
    await settle()
    assert c.sent == [("/api/devices/0/set", {"value": True})], c.sent
    assert m.view(m.devices[0]).sync == "waiting"
    # A poll that started before the acknowledgement may carry the old value:
    # it must neither confirm nor flip the tile back.
    m.apply_snapshot([dev()], clock[0] - 10)
    v = m.view(m.devices[0])
    assert v.on and v.sync == "waiting", (v.on, v.sync)
    # A later poll reporting the new state confirms it.
    advance(500)
    m.apply_snapshot([dev(is_on=True)], clock[0])
    v = m.view(m.devices[0])
    assert v.on and v.sync == "ok", (v.on, v.sync)
    assert 0 in m.flash


async def test_rapid_taps_are_serialized_latest_wins():
    m, c, _ = setup(dev())
    c.gate = asyncio.Event()
    m.set_power(m.devices[0], True)
    await settle()
    m.set_power(m.devices[0], False)
    m.set_power(m.devices[0], True)
    m.set_power(m.devices[0], False)
    await settle()
    assert c.in_flight == 1 and c.sent == []
    c.gate.set()
    await settle()
    await settle()
    assert c.max_in_flight == 1, c.max_in_flight
    assert c.sent == [("/api/devices/0/set", {"value": True}), ("/api/devices/0/set", {"value": False})], c.sent
    assert not m.view(m.devices[0]).on


async def test_unconfirmed_then_cleared():
    m, c, toasts = setup(dev())
    m.tap(m.devices[0])
    await settle()
    advance(M.CONFIRM_MS + 1)
    m.tick()
    v = m.view(m.devices[0])
    assert v.sync == "unconfirmed" and not v.on, (v.sync, v.on)
    assert toasts and toasts[-1][0] == "warn" and "still reports off" in toasts[-1][1], toasts
    assert not m.has_active_intent()
    advance(M.UNCONFIRMED_HOLD_MS + 1)
    m.tick()
    assert m.view(m.devices[0]).sync == "ok"


async def test_unknown_state_toggles_once():
    m, c, toasts = setup(dev(state_error="stale"))
    v = m.view(m.devices[0])
    assert v.unknown and not v.on_known and v.sub == "State unknown", v.sub
    m.tap(m.devices[0])
    m.tap(m.devices[0])
    await settle()
    assert c.sent == [("/api/devices/0/toggle", {})] or c.sent == [("/api/devices/0/toggle", None)], c.sent
    assert toasts and toasts[-1][0] == "warn", toasts


async def test_power_tap_keeps_queued_brightness():
    # Brightness 30% in flight, 80% queued, then On: 80% must still be sent
    # and the brightness slot must not drop the pending power state.
    m, c, _ = setup(dev(type="dimmable_light", has_brightness=True, brightness=10))
    c.gate = asyncio.Event()
    m.set_brightness(m.devices[0], 30, True)
    await settle()
    m.set_brightness(m.devices[0], 80, True)
    m.set_power(m.devices[0], True)
    await settle()
    assert m.view(m.devices[0]).on, "pending power state lost"
    c.gate.set()
    for _ in range(4):
        await settle()
    bri = [b["value"] for p, b in c.sent if p.endswith("set_brightness")]
    pw = [b["value"] for p, b in c.sent if p.endswith("/set")]
    assert bri == [30, 80], c.sent
    assert pw == [True], c.sent


async def test_unconfirmed_on_unreadable_device_stays_unknown():
    # After expiry an unreadable device must not be presented as "off".
    m, c, toasts = setup(dev(state_error="stale"))
    m.tap(m.devices[0])
    await settle()
    advance(M.CONFIRM_MS + 1)
    m.tick()
    m.apply_snapshot([dev(state_error="stale")], clock[0])   # polls keep failing to read it
    d = m.devices[0]
    v = m.view(d)
    assert v.sync == "unconfirmed" and v.unknown and not v.on_known, (v.sync, v.unknown, v.on_known)
    assert v.sub == "State unknown", v.sub
    _, title, detail = m.status(d, v)
    assert "reports off" not in detail and "can't be read" in detail, detail
    assert "reports off" not in toasts[-1][1], toasts


async def test_brightness_debounced():
    m, c, _ = setup(dev(type="dimmable_light", has_brightness=True, is_on=True, brightness=40))
    for v in (45, 50, 62, 70):
        m.set_brightness(m.devices[0], v, False)
        advance(20)
        m.tick()
    assert m.view(m.devices[0]).bri == 70
    assert c.sent == []
    advance(M.DEBOUNCE_MS)
    m.tick()
    await settle()
    assert c.sent == [("/api/devices/0/set_brightness", {"value": 70})], c.sent
    # Power and brightness are independent slots.
    m.set_power(m.devices[0], False)
    await settle()
    assert m.get_intent(0, "bri") is not None
    assert c.sent[-1] == ("/api/devices/0/set", {"value": False})


async def test_scene_steps_queue():
    m, c, _ = setup(dev(type="scene", scene_index=0, scene_count=3, scene_state="Off"))
    c.gate = asyncio.Event()
    m.tap(m.devices[0])
    m.tap(m.devices[0])
    await settle()
    assert m.get_intent(0, "power").target == 2
    c.gate.set()
    await settle()
    await settle()
    assert len(c.sent) == 2 and all(p.endswith("/toggle") for p, _ in c.sent), c.sent


def scene(**kw):
    d = dev(type="scene", scene_index=0, scene_count=3, scene_state="Off", scene_next=1)
    d.update(kw)
    return d


async def test_scene_timeout_boundary_ack_wins():
    # The poll predicted state 2, but the toggle timeout expired: the server
    # answers 0, and the intent follows that, confirmed by a poll at 0.
    m, c, toasts = setup(scene(scene_index=1, scene_state="Dim", scene_next=0))
    m.apply_snapshot([scene(scene_index=1, scene_state="Dim", scene_next=2)], clock[0])
    c.reply = lambda p, n: {"scene_index": 0}
    m.tap(m.devices[0])
    assert m.get_intent(0, "power").target == 2   # first tap follows scene_next
    await settle()
    it = m.get_intent(0, "power")
    assert it.target == 0 and it.phase == "waiting", (it.target, it.phase)
    advance(300)
    m.apply_snapshot([scene(scene_index=0, scene_next=1)], clock[0])
    assert m.get_intent(0, "power") is None
    assert m.view(m.devices[0]).sync == "ok" and not toasts, toasts


async def test_scene_slow_request_unchanged():
    m, c, toasts = setup(scene())
    c.gate = asyncio.Event()
    c.reply = lambda p, n: {"scene_index": 1}
    m.tap(m.devices[0])
    await settle()
    advance(100)
    # No ack yet: a poll, even one reporting something else, resolves nothing.
    m.apply_snapshot([scene(scene_index=2, scene_next=0)], clock[0])
    it = m.get_intent(0, "power")
    assert it is not None and it.phase == "sending" and not it.resolve_any
    c.gate.set()
    await settle()
    assert m.get_intent(0, "power").phase == "waiting"
    # A poll that started before the ack is ignored.
    m.apply_snapshot([scene(scene_index=2, scene_next=0)], clock[0] - 500)
    assert m.get_intent(0, "power") is not None


async def test_scene_other_controller_resolves_without_unconfirmed():
    m, c, toasts = setup(scene())
    c.reply = lambda p, n: {"scene_index": 1}
    m.tap(m.devices[0])
    await settle()
    advance(200)
    m.apply_snapshot([scene(scene_index=2, scene_state="Bright", scene_next=0)], clock[0])
    assert m.get_intent(0, "power") is None
    v = m.view(m.devices[0])
    assert v.sync == "ok" and v.sub == "Bright", (v.sync, v.sub)
    advance(M.CONFIRM_MS * 3)
    m.tick()
    assert not toasts, toasts


async def test_scene_without_scene_index_ack_keeps_exact_match():
    # Older server: no scene_index in the reply, a mismatch ends up unconfirmed.
    m, c, toasts = setup(scene())
    m.tap(m.devices[0])
    await settle()
    advance(200)
    m.apply_snapshot([scene(scene_index=2, scene_next=0)], clock[0])
    assert m.get_intent(0, "power").phase == "waiting"
    advance(M.CONFIRM_MS + 1)
    m.tick()
    assert m.view(m.devices[0]).sync == "unconfirmed" and toasts[-1][0] == "warn", toasts


async def test_scene_rapid_taps_reconcile_per_ack():
    m, c, _ = setup(scene(scene_count=4, scene_index=1, scene_state="A", scene_next=2))
    c.gate = asyncio.Event()
    # The server resets to 0 on the first toggle, then steps on.
    c.reply = lambda p, n: {"scene_index": n - 1}
    for _ in range(3):
        m.tap(m.devices[0])
    await settle()
    it = m.get_intent(0, "power")
    assert it.target == 0, it.target          # 2, 3, 0 predicted
    assert len(it.queue) == 2
    c.gate.set()
    for _ in range(4):
        await settle()
    it = m.get_intent(0, "power")
    assert len(c.sent) == 3 and it.phase == "waiting" and it.resolve_any
    assert it.target == 2, it.target          # last ack said 2, nothing queued
    # A mid-chain ack corrects the prediction too: reply 0 for the first of 3.
    m2, c2, _ = setup(scene(scene_count=4, scene_index=1, scene_next=2))
    c2.gate = asyncio.Event()
    c2.reply = lambda p, n: {"scene_index": 0 if n == 1 else n - 1}
    for _ in range(3):
        m2.tap(m2.devices[0])
    c2.gate.set()
    await settle()
    await settle()
    it2 = m2.get_intent(0, "power")
    assert it2.target == 2 and not it2.queue, (it2.target, it2.queue)
    advance(100)
    m2.apply_snapshot([scene(scene_count=4, scene_index=2, scene_next=3)], clock[0])
    assert m2.get_intent(0, "power") is None


async def test_scene_missing_scene_next_falls_back():
    d = scene(scene_index=1, scene_state="Dim")
    del d["scene_next"]
    m, c, _ = setup(d)
    m.tap(m.devices[0])
    assert m.get_intent(0, "power").target == 2
    m, c, _ = setup(scene(scene_index=2, scene_next=2))   # scene_next wins
    m.tap(m.devices[0])
    assert m.get_intent(0, "power").target == 2
    m, c, _ = setup(scene(scene_index=2, scene_state="Bright"))
    m.tap(m.devices[0])
    assert m.get_intent(0, "power").target == 1


async def test_non_scene_unaffected_by_scene_fields():
    m, c, _ = setup(dev(scene_next=2))
    c.reply = lambda p, n: {"scene_index": 5}
    m.tap(m.devices[0])
    await settle()
    it = m.get_intent(0, "power")
    assert it.kind == "power" and it.target is True and not it.resolve_any
    advance(100)
    m.apply_snapshot([dev()], clock[0])          # reports off: still waiting
    assert m.get_intent(0, "power") is not None
    m.apply_snapshot([dev(is_on=True)], clock[0])
    assert m.get_intent(0, "power") is None


async def test_failure_reverts_and_reports():
    m, c, toasts = setup(dev())
    c.fail = OSError("boom")
    m.tap(m.devices[0])
    await settle()
    v = m.view(m.devices[0])
    assert not v.on and v.sync == "ok", (v.on, v.sync)
    assert toasts[-1][0] == "error" and "unreachable" in toasts[-1][1], toasts


async def test_offline_is_not_tappable():
    m, c, toasts = setup(dev(is_healthy=False))
    m.tap(m.devices[0])
    await settle()
    assert c.sent == [] and m.view(m.devices[0]).sub == "Offline"


async def test_button_press_detected_once():
    b = dev(type="button", controllable=False)
    m, c, _ = setup(b)
    presses = []
    m.on_press = presses.append
    v0 = m.version
    advance(2000)
    m.apply_snapshot([dict(b)], clock[0])
    assert m.version == v0, "unchanged snapshot must not redraw"
    m.apply_snapshot([dict(b, last_event_type="single_press", last_event_age_ms=100)], clock[0])
    assert len(presses) == 1
    advance(2000)
    m.apply_snapshot([dict(b, last_event_type="single_press", last_event_age_ms=2100)], clock[0])
    assert len(presses) == 1, "same press seen again"
    advance(2000)
    m.apply_snapshot([dict(b, last_event_type="single_press", last_event_age_ms=50)], clock[0])
    assert len(presses) == 2


async def test_reload_drops_mismatched_intents():
    m, c, _ = setup(dev())
    c.gate = asyncio.Event()
    m.tap(m.devices[0])
    m.apply_snapshot([dev(name="Other")], clock[0])
    assert m.get_intent(0, "power") is None
    c.gate.set()
    await settle()


async def test_resume_reads_updating_not_stale():
    m, c, _ = setup(dev())
    advance(60000)                      # screen was off: no polls for a minute
    assert m.freshness()[0] == "stale"
    m.resume()
    assert m.freshness() == ("connecting", "Updating…") and m.poll_now
    assert m.status(m.devices[0], m.view(m.devices[0]))[0] != "stale"
    assert await m.poll()               # FakeClient answers with an empty list
    assert m.freshness()[0] == "live", m.freshness()


async def test_resume_then_failed_poll_is_stale():
    m, c, _ = setup(dev())
    advance(60000)
    m.resume()

    async def down(path, timeout=5.0):
        raise OSError("unreachable")
    c.get = down
    assert not await m.poll()
    assert m.freshness()[0] == "stale", m.freshness()


async def test_auto_off_left_format():
    f = M.auto_off_left
    assert [f(1), f(1000), f(1001), f(42000), f(59999)] == ["1s", "1s", "2s", "42s", "1m 00s"], \
        [f(1), f(1000), f(1001), f(42000), f(59999)]
    assert f(245000) == "4m 05s" and f(599000) == "9m 59s" and f(599001) == "10m"
    assert f(600000) == "10m" and f(12 * 60000 + 59000) == "12m" and f(3599000) == "59m"
    assert f(3600000) == "1h 00m" and f(3900000) == "1h 05m" and f(86400000) == "24h 00m"
    assert M.auto_off_period(1800) == "30m" and M.auto_off_period(5400) == "1h30m" and M.auto_off_period(90) == "1m30s"


async def test_auto_off_countdown_and_hide_rules():
    on = dict(is_on=True, auto_off_seconds=600, auto_off_in_ms=125000)
    m, c, _ = setup(dev(**on))
    d = m.devices[0]
    assert m.view(d).auto_off_ms == 125000
    advance(5000)                                   # counted down from the poll's arrival
    assert m.view(d).auto_off_ms == 120000
    assert m.status(d, m.view(d)) == ("ok", "Confirmed by device", "Switches off in 2m 00s. Updated 5s ago")
    advance(200000)                                 # never below 1 ms
    m.last_ok_at = clock[0]
    assert m.view(d).auto_off_ms == 1
    # Unchanged except the remaining time: no redraw.
    m, c, _ = setup(dev(**on))
    v0 = m.version
    advance(2000)
    m.apply_snapshot([dev(**dict(on, auto_off_in_ms=123000))], clock[0])
    assert m.version == v0, "a ticking countdown must not redraw"
    # It appearing or vanishing does redraw.
    m.apply_snapshot([dev(is_on=True, auto_off_seconds=600)], clock[0])
    assert m.version > v0 and m.view(m.devices[0]).auto_off_ms == 0
    d = m.devices[0]
    assert m.status(d, m.view(d))[2].startswith("Auto off after 10m. Updated")

    # Hidden: off, unknown state, offline, pending command, lost connection, resume.
    m, c, _ = setup(dev(**dict(on, is_on=False)))
    assert m.view(m.devices[0]).auto_off_ms == 0
    m, c, _ = setup(dev(**dict(on, state_error="x")))
    assert m.view(m.devices[0]).auto_off_ms == 0
    m, c, _ = setup(dev(**dict(on, is_healthy=False)))
    assert m.view(m.devices[0]).auto_off_ms == 0
    m, c, _ = setup(dev(**on))
    c.gate = asyncio.Event()
    m.tap(m.devices[0])                             # pending command (turning off)
    assert m.view(m.devices[0]).auto_off_ms == 0
    c.gate.set()
    await settle()
    m, c, _ = setup(dev(**on))
    advance(60000)
    assert m.freshness()[0] == "stale" and m.view(m.devices[0]).auto_off_ms == 0
    m.resume()                                      # "Updating…" over the cached snapshot
    assert m.freshness()[0] == "connecting" and m.view(m.devices[0]).auto_off_ms == 0
    d = m.devices[0]
    assert "Switches off" not in m.status(d, m.view(d))[2]
    # A scene or a button never shows one.
    m, c, _ = setup(dev(type="button", controllable=False, auto_off_in_ms=5000))
    assert m.view(m.devices[0]).auto_off_ms == 0


async def test_no_auto_off_fields_is_unchanged():
    m, c, _ = setup(dev(is_on=True))
    d = m.devices[0]
    assert m.view(d).auto_off_ms == 0
    assert m.status(d, m.view(d)) == ("ok", "Confirmed by device", "Updated just now")
    # remaining time without a period (a device on a shared output)
    m, c, _ = setup(dev(is_on=True, auto_off_in_ms=90000))
    d = m.devices[0]
    assert m.view(d).auto_off_ms == 90000
    assert m.status(d, m.view(d))[2] == "Switches off in 1m 30s. Updated just now"


def scene(index=0, **kw):
    d = dev(index, type="scene", name="Evening", scene_count=3, scene_index=0, scene_state="Off", scene_next=1)
    d.update(kw)
    return d


SCHED = dict(schedule_next_in_ms=2 * 3600 * 1000, schedule_next_local="2026-11-30T16:12:00+01:00",
             schedule_next_state="Evening")


async def test_schedule_next_text():
    # Not converted: the controller's wall time, whatever the offset.
    m, c, _ = setup(scene(**SCHED))
    d = m.devices[0]
    assert m.schedule_next(d) == "Evening 16:12", m.schedule_next(d)
    m, c, _ = setup(scene(**dict(SCHED, schedule_next_local="2026-11-30T16:12:00-08:00")))
    assert m.schedule_next(m.devices[0]) == "Evening 16:12"
    # The weekday when more than 18 h away, from the date in the string.
    m, c, _ = setup(scene(**dict(SCHED, schedule_next_in_ms=18 * 3600 * 1000 + 1, schedule_next_local="2026-12-01T10:30:00+01:00")))
    assert m.schedule_next(m.devices[0]) == "Evening Tue 10:30", m.schedule_next(m.devices[0])
    m, c, _ = setup(scene(**dict(SCHED, schedule_next_in_ms=18 * 3600 * 1000)))
    assert m.schedule_next(m.devices[0]) == "Evening 16:12"     # exactly 18 h: no weekday
    # Time since the snapshot counts: 18 h + 1 s away, 2 s later it is under.
    m, c, _ = setup(scene(**dict(SCHED, schedule_next_in_ms=18 * 3600 * 1000 + 1000)))
    assert "Mon" in m.schedule_next(m.devices[0])
    advance(2000)
    m.last_ok_at = clock[0]
    assert m.schedule_next(m.devices[0]) == "Evening 16:12"
    # Weekdays across a month and a year end, and a leap day.
    assert [M._weekday(*x) for x in ((2026, 11, 30), (2026, 12, 31), (2027, 1, 1), (2028, 2, 29), (2000, 1, 1))] == [1, 4, 5, 2, 6]


async def test_schedule_next_absent_or_not_a_scene():
    m, c, _ = setup(scene())                                    # no schedule, or an older controller
    assert m.schedule_next(m.devices[0]) == ""
    m, c, _ = setup(scene(schedule_next_in_ms=5000))             # partial fields
    assert m.schedule_next(m.devices[0]) == ""
    m, c, _ = setup(scene(schedule_next_state="Evening", schedule_next_local="soon"))
    assert m.schedule_next(m.devices[0]) == ""
    m, c, _ = setup(dev(**SCHED))                                # only scenes show it
    assert m.schedule_next(m.devices[0]) == ""
    # A scene's other behaviour is the same with and without the fields.
    a, _, _ = setup(scene())
    b, _, _ = setup(scene(**SCHED))
    assert a.view(a.devices[0]).sub == b.view(b.devices[0]).sub == "Off"


async def test_schedule_next_ticking_time_does_not_redraw():
    m, c, _ = setup(scene(**SCHED))
    v0 = m.version
    advance(2000)
    m.apply_snapshot([scene(**dict(SCHED, schedule_next_in_ms=2 * 3600 * 1000 - 2000))], clock[0])
    assert m.version == v0
    m.apply_snapshot([scene(**dict(SCHED, schedule_next_local="2026-11-30T16:13:00+01:00"))], clock[0])
    assert m.version > v0                                        # a new time does


async def test_schedule_next_hidden_when_stale():
    m, c, _ = setup(scene(**SCHED))
    advance(60000)
    assert m.freshness()[0] == "stale" and m.schedule_next(m.devices[0]) == ""
    m.apply_snapshot([scene(**SCHED)], clock[0])
    assert m.schedule_next(m.devices[0]) == "Evening 16:12"


async def test_schedule_next_gate_after_wake():
    # The occurrence passed while polling was paused: the cached snapshot
    # still holds it, and it must not be shown after the wake.
    m, c, _ = setup(scene(**SCHED))
    advance(60000)
    gen_before = m.wake_gen
    m.resume()
    assert m.schedule_next(m.devices[0]) == ""
    # A poll that was already in flight when the panel went to sleep started
    # before the wake. The model turns live on its answer, the line stays hidden.
    before = clock[0] - 61000
    m.apply_snapshot([scene(**SCHED)], before, gen_before)
    m.resuming = False
    assert m.freshness()[0] == "live" and m.schedule_next(m.devices[0]) == "", m.freshness()
    # A poll that started after the wake: shown again, even though the
    # device fields are unchanged (only the ticking time differs), and the
    # scene is repainted.
    advance(300)
    started = clock[0]
    advance(200)
    m.take_dirty()
    m.apply_snapshot([scene(**SCHED)], started, m.wake_gen)
    d = m.devices[0]
    assert m.schedule_next(d) == "Evening 16:12", m.schedule_next(d)
    assert m.take_dirty() == {0}, "the scene detail must be repainted when the gate opens"
    # Not hidden again by later polls.
    advance(2000)
    m.apply_snapshot([scene(**SCHED)], clock[0] - 100, m.wake_gen)
    assert m.schedule_next(m.devices[0]) == "Evening 16:12"


async def test_schedule_next_gate_same_tick():
    # Review finding 9: a poll that starts, then the wake, all in one
    # millisecond. The poll started before the wake, so its answer must not
    # open the gate; a poll started after the wake in the same millisecond
    # must. Driven through poll() with a held reply.
    m, c, _ = setup(scene(**SCHED))
    advance(60000)
    release = asyncio.Event()

    async def held(path, timeout=5.0):
        await release.wait()
        return [scene(**SCHED)]
    c.get = held
    early = asyncio.create_task(m.poll())
    await asyncio.sleep(0)                  # the poll has started (same tick)
    m.resume()                              # the wake, in the same millisecond
    release.set()
    assert await early
    m.resuming = False
    assert m.freshness()[0] == "live" and m.schedule_next(m.devices[0]) == "", "a poll started before the wake opened the gate"

    async def now(path, timeout=5.0):
        return [scene(**SCHED)]
    c.get = now
    assert await m.poll()                   # started after the wake, same tick
    assert m.schedule_next(m.devices[0]) == "Evening 16:12"


async def test_schedule_next_gate_with_poll():
    m, c, _ = setup(scene(**SCHED))
    advance(60000)
    m.resume()
    answers = [[scene(**SCHED)]]

    async def get(path, timeout=5.0):
        return answers[0]
    c.get = get
    assert await m.poll()
    assert m.freshness()[0] == "live" and m.schedule_next(m.devices[0]) == "Evening 16:12"
    # A failed first poll after the wake leaves it hidden (and stale).
    m, c, _ = setup(scene(**SCHED))
    advance(60000)
    m.resume()

    async def down(path, timeout=5.0):
        raise OSError("unreachable")
    c.get = down
    assert not await m.poll()
    assert m.schedule_next(m.devices[0]) == ""
    # The auto-off countdown has its own, simpler rule: unaffected by the gate.
    m, c, _ = setup(dev(is_on=True, auto_off_seconds=600, auto_off_in_ms=125000))
    advance(1000)
    m.resume()
    m.apply_snapshot([dev(is_on=True, auto_off_seconds=600, auto_off_in_ms=120000)], clock[0] - 500)
    m.resuming = False
    assert m.view(m.devices[0]).auto_off_ms == 120000


def run():
    tests = [(k, v) for k, v in sorted(globals().items()) if k.startswith("test_")]
    failed = 0
    for name, fn in tests:
        try:
            asyncio.run(fn())
            print("ok  ", name)
        except Exception as e:  # noqa: BLE001
            failed += 1
            print("FAIL", name, repr(e))
    print("%d passed, %d failed" % (len(tests) - failed, failed))
    sys.exit(1 if failed else 0)


run()
