# Gotracker

![Go](https://github.com/gotracker/gotracker/workflows/Go/badge.svg)
 
## What is it?

It's a tracked music player written in Go.

## Why does this exist?

[Heucuva](https://github.com/heucuva/) needed to learn Go forever ago and figured this was a good way to do it.

## What does it play?

Files from/of the following formats/trackers:
* S3M - ScreamTracker 3
* MOD - Protracker/Fasttracker/Startrekker (_internally up-converted to S3M_)
* XM - Fasttracker II
* IT - Impulse Tracker
* Maybe more! (check the support list from the [gotracker/player](https://github.com/gotracker/player) library)

## What systems does it work on?

* Windows (Windows 2000 or newer)
  * Sound Card
    * WinMM (`WAVE_MAPPER` device)
    * DirectSound (via optional build flag: `directsound`)
    * PulseAudio (via optional build flag: `pulseaudio`; use the Linux build for WSL2)
  * File
    * Wave/RIFF file (built-in)
    * Flac (via optional build flag: `flac`)
  * Native routing (amd64 only)
    * JACK audio and MIDI (via optional build flag: `jack`)
    * VST2 effects and instruments (via optional build flag: `vst2`)
* Linux, including Ubuntu 20.04 or newer running under WSL2
  * Sound Card
    * PulseAudio (built-in)
  * File
    * Wave/RIFF file (built-in)
    * Flac (via optional build flag: `flac`)

## How do I build this thing?

### What you need

Use Go 1.26 or newer on Windows or Linux, including **Ubuntu 20.04 or newer
under WSL2**. For WSL2, install Go and run the Linux build commands inside
Ubuntu. The module selects Go 1.27.5 as its preferred toolchain. GoTracker builds against the
published Playback v1.7.0 module without a sibling checkout or cgo. MSVC is
only needed to build the Windows test DLLs, not to build GoTracker.

### How to build (on Windows)

1. First, load the project folder in VSCode.  If this is the first time you've ever opened a Go project, VSCode will splash up a thousand alerts asking to install various things for Go. Allow it to install them before continuing on.
2. Next, open a Terminal for `powershell`.
3. Enter the following commands
   ```powershell
   go mod download
   go build
   ```
   When the command completes, you should now have the gotracker.exe file. Drag an .S3M file on top of it!

On Windows amd64, enable JACK and native VST2 independently or together.
Neither backend requires cgo. From the GoTracker module directory, choose
one of these builds:

```powershell
go build -tags jack .
go build -tags vst2 .
go build -tags 'directsound,flac,jack,vst2' .
```

The default build can still list routing profiles and run `plugins scan`.
Opening a route whose backend was omitted reports the required tag and
follows the usual fallback or strict-mode rules. Build tags do not grant
permission to load a DLL.

### How to build (on Linux and WSL2)

1. Build the player with the following commands
   ```bash
   go mod download
   go build
   ```

On **WSL2 with Ubuntu 20.04 or newer**, the Linux build plays audio through
PulseAudio without a build tag. If WSLg is available, keep the `PULSE_SERVER`
value it sets for you. To check the connection setting and play a module,
run these commands in Ubuntu:

```bash
echo "$PULSE_SERVER"
./gotracker play song.it
```

Without WSLg, set `PULSE_SERVER` to a PulseAudio server reachable from
Ubuntu. For example, if the server runs on the Windows host, replace
`HOST_IP` with its address as seen from WSL2 and include the TCP port:

```bash
export PULSE_SERVER=tcp:HOST_IP:4713
```

See the [PulseAudio server string documentation](https://www.freedesktop.org/wiki/Software/PulseAudio/Documentation/User/ServerStrings/)
for other connection options. WAV and FLAC file export do not require an
audio server. For WinMM, DirectSound, JACK or VST2, use the Windows build.

## How does it work?

Not well, but it's good enough to play some moderately complex stuff.

## External routing

Routing is opt-in. Run `gotracker routes` to list Windows MIDI and stereo
audio ports. `gotracker routes routes.example.yaml` validates and lists the
[example profiles](routes.example.yaml) without opening a port or DLL. Use
a trusted local YAML file. A selected follower profile authorizes its named
clock input; other routes require `approved: true`. Do not enable a profile
supplied with a song without reviewing every route, including initial SysEx.

```text
gotracker play --routes studio.yaml --route-profile live-midi song.it
gotracker play --routes studio.yaml --route-profile software --strict-routes -O file -f mix.wav song.it
gotracker play --routes studio.yaml --route-profile live-midi --record-live -O file -f capture.flac song.it
```

`instruments` maps one-based instrument numbers to slots 1-250 and replaces
the sample with MIDI notes. `overrides` takes precedence over `slots`, then
saved `devices` names, then `plugins` (four bytes in IT file order), then
built-ins. Missing effects bypass; missing instruments are silent. Enable
`strict: true` or `--strict-routes` to reject an unavailable assignment.
Route diagnostics give the slot, selected route and reason for failure.
Remove an assignment or set `approved: false` to revoke it before next play.

### MIDI and capture

Choose exact, unique device names. Physical, virtual (for example loopMIDI)
and installed RTP-MIDI ports work through WinMM. Numeric device IDs are not
stable. Channel 0 preserves song channels and reserves the port; 1-16 remap
to one channel. Routes can share distinct channels, with one clock sender.
`latency` is a signed adjustment in seconds, added to saved MMID latency and
queued playback time. MIDI does not transmit PCM or restore plugin chunks.

The default `independent` clock sends no sync. `leader` uses 24 pulses per
quarter note and transport messages when `timing: true` (saved MMID slots
use their SendTiming flag). `follower` requires `clock_input`. Loss defaults
to pause and note cleanup until Start/Continue. `clock_loss: free-run` keeps
the last tempo and smooths returning pulses. Stop always pauses. Never feed
the output back into the clock input. Position changes select tracker rows;
they do not replay earlier effects or reconstruct held notes.

For Live 9 or newer use `live-midi` without a Remote Script. In the Live Set,
enable Track and Remote on the incoming cable, monitor channel 2, MIDI-map
CC74 to a control and enable Sync and external sync only when GoTracker
leads. Send the synth to a separate stereo cable, select its capture endpoint
as `audio.return` and exclude that cable from monitoring back to its input.
For Live as leader use `follow`, a separate clock cable, and disable clock
transmission from GoTracker. The follower input opens when this profile is
selected, even if no slots are mapped.

Set `rows_per_beat` and `rows_per_measure` for a non-default meter (defaults:
4 and 16). Use `legacy_ppq: true` for plugins expecting time derived from
sample position and the current tempo rather than accumulated musical beats.

`audio.send` adds a stereo insert; omit it for a synth return. `master: true`
routes the whole mix through that slot. `rate` is the device rate (default:
song output rate), `buffer` is capture pre-roll in device frames (default:
50 ms); `delay` is measured external round-trip time in song output frames,
excluding that buffer. `offset` is a signed correction and `tail` is extra
output frames after the last tick. `swap` and `mono` adjust return channels.
Use distinct cables. To calibrate `delay`, record an impulse through the
external path and count the frames from send to return at the output rate.
Exclude GoTracker's pre-roll and output queue; they are accounted for separately.
Direct stereo, dry/wet and forward slot returns are aligned at their merge
points, with compensation capped at ten seconds. This does not measure a DAW's
latency automatically. WinMM queued time is estimated, not a hardware cursor.

WAV and FLAC (`-tags flac`) exports exclude live devices, clocks, OSC,
editors and proxies by default. Only approved `offline: true` local software
may execute. `--record-live` enables real-time operation. Use stereo output
for tail drain. Capture waits up to two seconds for pre-roll. Dropped frames,
missing returns and overruns are diagnostics, not silence detection. A live
session should be restarted after a device, clock source or graph change.

### Windows VST2

`plugins scan` works without build tags. On Windows amd64, build with
`-tags vst2` for `plugins probe`, native playback, editors and offline
rendering of VST2 plugins.

```text
gotracker plugins scan C:\Music\VST2
gotracker plugins probe --allow-execution C:\Music\VST2\Example.dll
```

Scanning reads files only. Probe **runs native code** in a disposable helper,
not a sandbox. Approve only trusted files. The default timeout is 15 seconds;
use `--timeout=5s` to shorten it. Probing multiple selected files reports
duplicate IDs. Put the resolved path, exact lowercase SHA256, numeric ID and
shell child in `software`. For a shell use the selected child's ID and shell
selector. Playback checks the current file and saved identity, never a path
from the song. Re-scan and re-approve changed files. Trust also covers the
plugin's dependencies and any bridge or software it launches.

Approved playback is **in process**: a native crash or hang can terminate or
stall GoTracker. No VST3 substitution. Set `editor: true` for an interactive
window, close it normally, or leave the default headless. Map a matching
user-installed proxy (for example a jBridge wrapper) with `proxy: true` and
the proxy's fingerprint and compatible saved identity. No wrappers or plugins
are installed for you. A matching ID cannot guarantee chunk compatibility.

### External hosts

OSC is UDP control, not audio or discovery of arbitrary hosts. Restrict it to
trusted peers. `remote` maps normalized slot parameters to explicit addresses,
optional integer prefix `args`, ranges, and `integer` or `quantized` values.
Feedback is never echoed to MIDI. Reopen the profile after rearranging a rack.

* REAPER: adapt `reaper` to your project's `.ReaperOSC` control-surface
  patterns and exact FX name. Send the configured identity feedback within
  one second of opening; a `query` address can request an update if supported.
  Use `{track}` and `{fx}` in `identity`, `query`, `address` and `feedback`
  so they refer to the same FX after remapping. In `address` and `feedback`,
  `{param}` selects the parameter. Single OSC messages and bundles work.
* Carla: match `device` to the engine's OSC name and `rack` to the current
  plugin ID. `set_parameter_value` takes an integer and float; `set_program`
  takes an integer. Verify the rack order yourself before starting. Use the
  UDP port shown by Carla, not the TCP control port.
* JACK: build with `-tags jack` on Windows amd64 for routing and `jack-ports`.
  Use an independently installed, running JACK server and trusted client DLL.
  Obtain its SHA256 with `plugins scan`, not `probe`.
  `gotracker jack-ports studio.yaml carla rack` loads the approved client and
  lists ports. Set named MIDI input/output and left/right `jack.return` and
  optional `jack.send` pairs. `audio.send` enables the send pair. JACK supplies
  rate and block size, not transport. Graph loss requires reconnect by replay.
* Live 11+: install AbletonOSC separately and use `live-osc`. Set unique track,
  device and parameter names. The script must reply to the listening port;
  only one client can bind it. Discovery checks version, ranges and quantization
  at startup. Do not also map the same parameter to MIDI CC.

### Virtual host tests

From the GoTracker module directory, test against published dependencies
without connecting to an installed host or opening a hardware port:

```powershell
$env:CGO_ENABLED = '0'
$env:GOWORK = 'off'
$env:GOTRACKER_TEST_LIVE = '0'
go test -mod=readonly -count=1 ./...
```

The default suite checks bundled REAPER identity and feedback, the Carla
profile with loopback OSC and virtual JACK, and the script-free Live profile
with virtual MIDI clock, CC, notes and audio capture. It does not establish
compatibility with any installed version of those hosts.

For local Windows fixture tests, set `GOTRACKER_TEST_CL` to the full path to
MSVC's Hostx64/x64 compiler, `CGO_ENABLED=0`, and optionally
`GOTRACKER_TEST_EDITOR=1`. Run `go test -tags vst2 -count=1 ./internal/vst ./internal/host`.
The tests build their own temporary DLLs. No external DAW is required.

### Checking an installed host

Use a disposable project and a dedicated cable at low monitor volume. From
the GoTracker module directory, select a trusted independent or leader profile.
The following test opens **approved slot 1 twice**, sets parameter 0 to 50%,
and sends MIDI note 60 on an assigned output, including transport if enabled.
Use an OSC feedback address for a controller. For a synth, configure a MIDI
output and a separate stereo return. The first 100 ms must be quiet on both
channels (absolute sample values at most 0.001); silence any other inputs or
lingering tails before testing. For JACK, add `-tags jack` to the `go test`
command below. No external test runs by default.

```powershell
$env:CGO_ENABLED = '0'
$env:GOTRACKER_INTEROP_ROUTES = 'C:\Music\studio.yaml'
$env:GOTRACKER_INTEROP_PROFILE = 'live-midi'
$env:GOTRACKER_INTEROP_VERSION = 'replace with host and exact version'
$env:GOTRACKER_TEST_LIVE = '1'
try {
  go test -count=1 ./internal/host -run '^TestInstalledHost$' -v
} finally {
  Remove-Item Env:GOTRACKER_TEST_LIVE
}
```

Record the host, version, driver, graph and result for each run. Signal on the
return only proves that audio arrived. Confirm the intended instrument, CC,
transport and note release in the host. Check Live 9, Live 10 and a current
release separately. For REAPER, verify the FX response and repeat with the FX
moved to check rejection. For Carla, check the rack index and program change
against that release. With JACK, disconnect a selected port and stop the
server in separate runs; expect a reported failure, then restore and replay.

## IT subsongs

By default, playback stops at the end of the selected song. Use `-o` to
start at a particular order. With song repeats disabled, `--it-all-subsongs`
continues at the first unplayed IT order after each ending. Channels start
fresh, but shared effects and the mixer clock continue.

## Parallel rendering

The default, `--render-workers=0`, allows up to four workers, including the
playback goroutine. For sound devices and `--record-live`, the renderer checks
queued audio and recent render time against the tick deadline. It can render
inline while comfortably buffered and wake helpers when the queue runs low
or mixing approaches the deadline. Offline file exports favor throughput
and ignore queue pressure.

Playback estimates work from the block length, sample channels, interpolation
and private filters. Small batches stay inline even under pressure. Scheduling
does not change output format, interpolation or the voice budget.

`gotracker play --render-workers=4 song.it` renders eligible voices on the
playback goroutine and up to three background goroutines. Use
`--render-workers=1` for inline block rendering with no pool. The flag also
works with `play debug` and overrides the `RENDER_WORKERS` environment setting.

With `P = runtime.GOMAXPROCS(0)`, the automatic ceiling is `min(4, P)`.
Explicit nonzero counts are clamped to `1` through `max(min(4, P), P - 2)`.
For example, with `P = 12`, the maximum is 10, including the caller.

The pool is shared across songs, but each song starts with fresh timing
history. Tracing and
`--disable-block-voices` keep rendering inline. Shared hardware and channel
effects also stay on the playback goroutine.

The adaptive policy requires a Playback build with `SetPlaybackQueue`, such
as the current workspace build. Standalone builds using Playback v1.7.0
honor the worker count but use that version's original scheduling policy.

## Bugs

### Known bugs

| Tags | Notes |
|------|-------|
| `windows` `winmm` | Setting the number of channels to more than 2 may cause WinMM and/or Gotracker to do unusual things. You might be able to get a hardware 4-channel capable card (such as the Aureal Vortex 2 AU8830) to work, but driver inconsistencies and weirdnesses in WinMM will undoubtedly cause needless strife. |
| `pulseaudio` | PulseAudio support is offered through a Pure Go interface originally created by Johann Freymuth, called [jfreymuth/pulse](https://github.com/jfreymuth/pulse). While it seems to work pretty well, it does have some inconsistencies when compared to the FreeDesktop supported C interface. If you see an error about there being a "`missing port in address`" specifically when using a TCP connection string, make sure to append the default port specifier of `:4713` to the end of the `PULSE_SERVER` environment variable. |
| `windows` `directsound` | DirectSound integration is not great code. It works well enough after recent code changes fixing event support, but it's still pretty ugly. |
| `flac` | Flac encoding is still very beta. |

NOTE: for more known bugs, please check the list from the [gotracker/playback](https://github.com/gotracker/playback) library.

### Unknown bugs

* There are many, we're sure.
