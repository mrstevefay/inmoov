# Robot Head

Simple control software for an InMoov robot head, built for a non-technical user.

One Windows program (`Robot Head.exe`), nothing to install:

- **Finds the robot by itself.** No COM port to pick. It scans USB serial devices, ignores Bluetooth and built-in ports, and recognises the head by its greeting.
- **Installs the Arduino firmware itself.** If a board is plugged in without the firmware, one button loads it (Uno, Nano incl. old bootloader, Mega 2560 are tried in turn; `avrdude` is built in).
- **Set-up page** teaches it each servo's safe end stops, rest position and pin.
- **Control page**: sliders, canned moves (yes, no, look around, come alive), and text-to-speech with the jaw moving in time.
- **Eye cameras**: live view from up to two USB cameras and a "Follow faces" mode (eyes steer to the face, head follows). Face detection runs offline in the window using pico.js (MIT, https://github.com/nenadmarkus/picojs).
- Reconnects by itself after an unplug. Closes when its window is closed.

## Layout

| Path | What |
|---|---|
| `app/` | The PC program (Go). Web UI in `app/web/index.html`, served on `127.0.0.1:8642` and opened in an Edge app window. |
| `app/fw/*.hex` | Prebuilt firmware embedded in the program. |
| `app/tools/` | `avrdude` 8.0 for Windows (GPL-2.0, https://github.com/avrdudes/avrdude), embedded for firmware loading. |
| `firmware/RobotHead/` | Arduino sketch. Serial protocol is documented at the top of the file. |
| `docs/Instructions.pdf` | One-sheet guide that goes on the USB stick. |
| `build.sh` | Builds `dist/RobotHead-USB/` and a zip of it. |

## Defaults

Pins on a Mega follow the usual InMoov/MyRobotLab head wiring: head turn 13, neck 12, eye X 22, eye Y 24, jaw 26. On an Uno/Nano: 10, 9, 5, 6, 3. All changeable on the Set-up page.

Settings and a log live in `%AppData%\RobotHead\`.

## Testing without a robot

`ROBOTHEAD_PORT=<port>` forces a port, `ROBOTHEAD_NOBROWSER=1` stops the window opening. Compile the sketch with `-DSELFTEST` to run its built-in checks in `simavr`.
