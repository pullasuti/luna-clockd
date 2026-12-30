# Another clock model

clockd is written for the Lenovo Smart Clock Essential CD-4N341Y. Much of it doesn't care about
the hardware: Home Assistant, the web UI, the alarms, Music Assistant, the wake word models. This
page lists the parts that do, for somebody who has root on a similar clock and wants to see what
fits.

Getting root is not part of this repository. For the Alexa model (CD-4N342Y) see
[issue #4](https://github.com/pullasuti/luna-clockd/issues/4). That model is also the example of a
finished port: `internal/board` calls it Iris, its hardware is in the `iris.go` files,
`internal/is31` and `internal/display/matrix.go`, and its scripts are in `device/iris/`. No release
has a package for it yet.

## Look first

These commands only read. As root on the clock:

```sh
cat /proc/asound/cards /proc/asound/pcm      # speaker and microphones
cat /proc/bus/input/devices                  # buttons, mute switch
for d in /sys/bus/i2c/devices/*-00*; do echo "$d $(cat $d/name)"; done    # LED driver, sensors
ls /sys/class/leds /sys/class/net            # lights, Wi-Fi
cat /proc/mtd /proc/mounts                   # storage
ps                                           # what the stock software runs
```

The device tree has the rest. Copy `/sys/firmware/fdt` to a PC; `dtc -I dtb -O dts fdt` turns it
into text.

**Before you post any of it:** the device tree and `/proc/cmdline` hold the clock's serial number,
logs hold MAC addresses and your Wi-Fi's name. Blank them. Don't post firmware dumps: they hold
your keys, and the firmware belongs to its makers.

## What clockd uses on the CD-4N341Y

Paths in the last column are under `satellite/`.

| Part | On the clock | Code |
|---|---|---|
| Speaker | ALSA `hw:0,2`, 48 kHz, 32 bit; the mixer switch `Dummy Power` turns the amplifier on | `internal/output` |
| Microphones | ALSA `hw:0,3`, two PDM microphones, 16 kHz, 32 bit | `internal/localmic` |
| Clock face | two TM1652 chips on `/dev/ttyS2` and `/dev/ttyS3`, 19200 baud 8O1, write only | `internal/display` |
| Status LEDs | SN3112 at I2C 1-0054, through a sysfs file of its driver | `internal/hw/hw.go` |
| Night light | `/sys/class/leds/night_light` | `internal/hw/hw.go` |
| Buttons, mute switch | `/dev/input/event0` (`gpio_keypad`) | `internal/hw/hw.go`, `cmd/clockd/peripherals.go` |
| Light and proximity | STK3311, found by its name in `/sys/bus/iio/devices` | `internal/hw/ambient.go` |
| Wi-Fi | the firmware's `wpa_supplicant`, through `/dev/socket/wpa_wlan0` | `internal/wifi` |
| Setup hotspot | the firmware's `hostapd` on a second interface, `uap0` | `device/setup-ap.sh` |
| Bluetooth proxy (optional) | the radio on `/dev/ttyS1` | `cmd/clockd/bluetooth.go` |
| USB drive (optional) | the USB-A socket, switched from adb to host mode | `cmd/clockd/usb.go` |
| Starting | two wrappers in place of `cast_installer` and `cast_cli`; `start.sh` stops the stock services and restarts clockd when it exits | `device/system/`, `device/start.sh` |

Two small programs try a part without clockd, built like clockd itself
(`CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o build/hwtest ./cmd/hwtest`):

- `cmd/hwtest` lists the sound devices, plays a tone or records a WAV file
- `cmd/seg` lights single segments of a TM1652 face

## In which order

1. **Keep the way back.** Let the stock software start at boot until clockd has run by hand for a
   while.
2. **Stop what holds the devices.** The stock software has the sound devices and the buttons open.
   For the CD-4N341Y the list is `UNWANTED` in `device/start.sh`.
3. **Look at the paths in the table before you start clockd.** A device it doesn't know is treated
   as the CD-4N341Y: clockd writes to `/dev/ttyS2`, `/dev/ttyS3` and the LED files. If your model
   has something else there, change that first.
4. **Start it by hand, without the helper programs.**
   [Build](../DETAILS.md#building-and-the-install-package) clockd and copy it to the clock together
   with the wake word models. On the PC, in `satellite/`:

   ```sh
   adb shell mkdir -p /data/local/clockd
   adb push build/clockd-arm64 models /data/local/clockd/
   ```

   On the clock, as root:

   ```sh
   cd /data/local/clockd
   ./clockd-arm64
   ```

   This is the folder where clockd looks for the models and keeps its settings. Any other writable
   folder works too, named with `-state`, for example `./clockd-arm64 -state /opt/clockd`.

   Nothing in the table has to work for this. The log names what is missing; the web UI (port 80)
   and Home Assistant's side (port 6053) come up without it.

   **Leave `bin/` out as long as adb over USB is your only way in.** Without
   `androidboot.debuggable=1` in `/proc/cmdline`, clockd takes the clock for a locked one and
   switches the USB port from adb to USB drives as it starts. It uses `bin/busybox` for that. A
   restart of the clock brings adb back.
5. **Give the model a name in the code.** `internal/board` tells which device clockd runs on, from
   the device tree and the kernel's command line. Code that drives hardware asks it, and the
   speaker already has one profile per device (`internal/output`). The CD-4N341Y has
   `axg_s420_v03gva` in `/proc/device-tree/amlogic-dt-id`.
6. **The installer comes last.** `install-clock.sh`, `device/install.sh` and `internal/release`
   refuse every other model on purpose.

One working part per pull request is easier to read than a whole port. If a part works as it is, that
is worth a line in the issue too. How to build and test: [CONTRIBUTING.md](../CONTRIBUTING.md).
