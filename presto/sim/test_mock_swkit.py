# Tests for sim/mock_swkit.py (CPython only: the mock is a PC tool).
#   python3 sim/test_mock_swkit.py
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import mock_swkit as S

clock = [1000.0]
timers = []  # [due, fn], fired by advance in due order


def fake_timer(seconds, fn):
    timers.append([clock[0] + seconds, fn])


def advance(seconds):
    end = clock[0] + seconds
    while True:
        due = sorted((t for t in timers if t[0] <= end), key=lambda t: t[0])
        if not due:
            break
        t = due[0]
        timers.remove(t)
        clock[0] = max(clock[0], t[0])
        t[1]()
    clock[0] = end


def setup(**dev):
    clock[0] = 1000.0
    del timers[:]
    S.now = lambda: clock[0]
    S.start_timer = fake_timer
    S.REPORT_DELAY = (0.5, 0.5)
    d = dict(dict(name="Fan", type="outlet"), **dev)
    S.DEVICES[:] = [d]
    S.init()
    return d


def poll():
    with S.LOCK:
        return S.snapshot()[0]


def send(d, action, **body):
    with S.LOCK:
        return S.command(d, action, body)


def test_expiry_cancels_set_for_revert():
    # Already on, timed on for longer than the period: the expiry switches
    # off and removes the revert, which must not switch the load back on.
    d = setup(is_on=True, auto_off_seconds=5)
    send(d, "set_for", value=True, seconds=8)
    advance(1)                       # the on was accepted at 0: a fresh 5 s period
    assert poll()["auto_off_in_ms"] == 4000, poll()
    advance(5)                       # past the period (and its off report)
    assert poll()["is_on"] is False
    advance(5)                       # past the revert's time
    r = poll()
    assert r["is_on"] is False and "auto_off_in_ms" not in r, r
    assert d["auto_off_at"] is None


def test_expiry_due_before_revert_without_a_poll():
    # No poll between expiry and revert: the expiry removed the revert, so
    # the revert does nothing.
    d = setup(is_on=True, auto_off_seconds=5)
    send(d, "set_for", value=True, seconds=8)
    advance(10)
    assert poll()["is_on"] is False


def test_revert_inside_period_still_runs():
    # A timed off from on reverts to on (an ordinary on: fresh period).
    d = setup(is_on=True, auto_off_seconds=5)
    send(d, "set_for", value=False, seconds=2)
    advance(1)
    assert poll()["is_on"] is False
    advance(1.5)
    r = poll()
    assert r["is_on"] is True and r["auto_off_in_ms"] == 4500, r
    advance(5)
    assert poll()["is_on"] is False


def test_replacement_keeps_target_and_only_latest_token_reverts():
    d = setup(auto_off_seconds=60)
    send(d, "set_for", value=True, seconds=10)
    advance(4)
    send(d, "set_for", value=True, seconds=10)   # replaces: revert to off at 14
    advance(7)                                    # first timer (10) is stale
    assert poll()["is_on"] is True
    advance(4)
    assert poll()["is_on"] is False


def test_stale_timer_cannot_cancel_replacement_accepted_before_expiry():
    # The confirmation review's history. On, 5 s period. A 6 s timed on at
    # t=0 (reported after 0.6 s) is replaced at t=4.9 by a 2 s timed off
    # (reported after 1.5 s), accepted before the period ends at t=5: it
    # clears the deadline and inherits the revert target, on. The first
    # request's timer fires at t=6, while the off is not yet reported; it
    # must not expire anything or drop the replacement, which reverts to on
    # at t=6.9.
    d = setup(is_on=True, auto_off_seconds=5)
    S.REPORT_DELAY = (0.6, 0.6)
    send(d, "set_for", value=True, seconds=6)
    advance(4.9)
    S.REPORT_DELAY = (1.5, 1.5)
    send(d, "set_for", value=False, seconds=2)
    S.REPORT_DELAY = (0.1, 0.1)
    advance(2.2)                     # t=7.1
    r = poll()
    assert r["is_on"] is True, r
    assert 4790 <= r["auto_off_in_ms"] <= 4800, r   # period from the revert at 6.9


def test_polls_while_off_report_pending_cannot_cancel_replacement():
    # The same history with polls while the accepted off is still reported
    # as on (t=5.5 and t=6.2): a poll reflects only reported state and
    # triggers nothing.
    d = setup(is_on=True, auto_off_seconds=5)
    S.REPORT_DELAY = (0.6, 0.6)
    send(d, "set_for", value=True, seconds=6)
    advance(4.9)
    S.REPORT_DELAY = (1.5, 1.5)
    send(d, "set_for", value=False, seconds=2)
    S.REPORT_DELAY = (0.1, 0.1)
    advance(0.6)                     # t=5.5
    r = poll()
    assert r["is_on"] is True and "auto_off_in_ms" not in r, r
    advance(0.7)                     # t=6.2: the stale timer has fired
    assert poll()["is_on"] is True
    advance(0.3)                     # t=6.5: the off is reported
    assert poll()["is_on"] is False
    advance(0.6)                     # t=7.1
    assert poll()["is_on"] is True


def test_reports_apply_in_write_order():
    # A slow report of an older write arriving after a newer one is ignored.
    d = setup()
    S.REPORT_DELAY = (1.5, 1.5)
    send(d, "set", value=True)
    S.REPORT_DELAY = (0.2, 0.2)
    send(d, "set", value=False)
    advance(2)
    assert poll()["is_on"] is False


def test_scene_next_schedule_fields():
    d = setup(name="Evening", type="scene", scene_states=["Off", "On"], next_in_s=3 * 3600, next_state="On")
    r = poll()
    assert r["schedule_next_state"] == "On" and 2 * 3600 < r["schedule_next_in_ms"] / 1000 <= 3 * 3600, r
    local = r["schedule_next_local"]
    assert len(local) == 25 and local[10] == "T" and local[22] == ":" and local[19] in "+-", local
    advance(3 * 3600 + 1)            # passed: no next attempt, fields omitted
    assert not any(k.startswith("schedule_") for k in poll())
    setup(name="Plain", type="scene", scene_states=["Off", "On"])
    assert not any(k.startswith("schedule_") for k in poll())


def run():
    tests = [(k, v) for k, v in sorted(globals().items()) if k.startswith("test_")]
    failed = 0
    for name, fn in tests:
        try:
            fn()
            print("ok  ", name)
        except Exception as e:
            failed += 1
            print("FAIL", name, repr(e))
    print("%d/%d passed" % (len(tests) - failed, len(tests)))
    return failed


if __name__ == "__main__":
    sys.exit(1 if run() else 0)
