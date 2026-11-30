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

## todo

* mcp23017 support (input/output)
* Influx logging - outputs state/state change
* 1wire sensor support (thermostat)
* remote iodriver - outputs to other swkit instance

## readonly raspberry OS

https://github.com/hubertat/readonlyrpi

