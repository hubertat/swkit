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

The config editors (TUI and web) show the field as "Auto off" and accept `30m`, `1h30m`, `90s` or plain seconds; fractions and anything over 24 h are rejected. The remaining time is shown in the TUI, the diagnostics page, the control page (`off in 12m`), the Presto panel and the AI agent tools. Color lights cannot be edited in the editors, set the field in `config.json`. A value out of range in a hand-edited config is refused on reload and the running config stays active.

Limits:

* Only the daemon enforces timers. The standalone TUI (`cmd/tui`) shows the setting and says timers are not running there.
* A device switched on outside swkit (wall switch, other controller, raw I/O in the TUI) gets its timer when swkit first reads it as on: at once for GPIO and MCP23017, after the Shelly MQTT report, after the next poll for Wago (a long poll interval can miss a short switch-on), up to 20 s later for Grenton. For 30 s after swkit itself writes to an output (longer for a slowly polled Wago) a change made outside swkit is not noticed. An off-then-on between two readings looks like "still on".
* Running timers are not saved. After a restart or reload, a device found on gets a full period.
* A rejected off is retried after the shorter of the period and 60 s. An off the driver accepted but the device did not carry out is only noticed when the device is next read as on, and then gets one more full period; while a driver cannot be read, nothing happens.
* swkit believes a driver that keeps reporting a wrong state as healthy.
* Devices on one output share one timer with the shortest period (setup warns). Two outputs for one load are independent, for example a Shelly dimmer component used as `d_out` by one device and as `a_out` by an analog-only one; setup warns, and configure auto off on one of them. An analog output that is brightness for one device and power for an analog-only one is not supported.
* Auto off wins over "turn on for N seconds": when it switches a device off, the pending revert is cancelled.
* A brightness or colour change restarts a running period; on a light with a separate power output it never starts one. On an analog-only light the level is the power: a positive level switches it on and starts the period, the minimum level switches it off.
* A reload waits up to 10 s for writes already inside a driver; one that is stuck longer can still reach the hardware after the new config started.
* HomeKit does not send a repeated "on" for an accessory it shows as on, so that does not restart the timer (buttons, scenes, the web pages, the TUI and the agent do).
* There is no "keep on this time" override; switch the device on again to restart the period.

Rollout: nothing changes until a period is configured; a timer takes effect at the next start or reload. Rolling back to an older binary ignores `AutoOffSeconds` and an editor save with it drops the field; every save writes a timestamped backup next to the config, restore from that after rolling forward again. Upgrade the daemon and the standalone TUI together.

## todo

* mcp23017 support (input/output)
* Influx logging - outputs state/state change
* 1wire sensor support (thermostat)
* remote iodriver - outputs to other swkit instance

## readonly raspberry OS

https://github.com/hubertat/readonlyrpi

