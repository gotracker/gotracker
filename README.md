# Gotracker

![Go](https://github.com/gotracker/gotracker/workflows/Go/badge.svg)
 
## What is it?

It's a tracked music player written in Go.

## Why does this exist?

[Heucuva](https://github.com/heucuva/) needed to learn Go forever ago and figured this was a good way to do it.

## What does it play?

Files from/of the following formats/trackers:
* S3M - ScreamTracker 3, including AdLib instruments. Playback uses stereo OPL3 by default. Use `play --dual-opl2` for stereo OPL2 or `play --opl3=false` for mono OPL2.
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

## Playback profiles

`gotracker play song.it` plays the selected song once. Use `-l` or
`--loop-song` to repeat it. Playlists and file exports also play each song
once by default. Additional IT subsongs are opt-in.

Playback follows the instrument's interpolation setting, then the song's.
Otherwise it uses A1200 Paula playback on eligible MODs and adaptive
eight-tap sinc (`sinc8lp`) elsewhere. MOD periods map to the nearest note.
New note actions and stereo OPL3 are enabled.

Output defaults to 48,000 Hz, 16-bit stereo PCM with 100% stereo separation.
WAV exports support 8-, 16- and 24-bit PCM. Use `--bits-per-sample 24` to
write signed 24-bit samples directly from the mix. Stereo WAV exports use
WAVEFORMATEX by default. Use `--wav-format-ex=false` for a classic
PCM header or `--profile legacy` for the previous playback and WAV defaults.

```text
gotracker profiles
gotracker profiles pt2/a500
gotracker play --profile protracker-2/amiga-500 song.mod
gotracker play --profile pt2/a500 -S 65 song.mod
gotracker play --profile studio/sinc8lp -O file -f mix.wav song.xm
gotracker play -O file -f master.wav --bits-per-sample 24 song.it
```

`gotracker profiles` lists eight built-ins plus any custom presets, without
opening a device. Use a full name or a short name: `default`, `legacy`, `pt2`
(A500), `st3` (SB Pro 2), `ft2`, `it`, `sinc` (adaptive eight-tap) or
`headphones` (35% separation). `play debug` accepts the same profiles.
Older shortcuts such as `pt2/a1200`, `st3/gus`, `it212`, `cubic` and `sinc8`
still work by name. Use `gotracker profiles NAME` to inspect a preset.

#### Custom profiles

Pass `--profiles-file PATH` to `profiles` or `play`, or set
`GOTRACKER_PROFILES_FILE` in the environment or a `.env` file. The flag wins.
The file adds named presets; it does not select one. Choose with `--profile`
or `PLAYBACK_PROFILE`. See [profiles.example.yaml](profiles.example.yaml).

```yaml
profiles:
  fast-gus:
    aliases: [ft-gus]
    description: FastTracker on Gravis UltraSound
    player: ft2.08
    platform: gus
    use-hardware-limits: true
  late-night:
    extends: fast-gus
    use-hardware-limits: false
    stereo-separation: 35
    max-physical-voices: 0
```

```text
gotracker profiles --profiles-file profiles.example.yaml fast-gus-phones
gotracker play --profiles-file profiles.example.yaml --profile ft-gus song.xm
```

`extends` defaults to `default` and accepts any built-in or custom name or
alias, regardless of declaration order. Use lowercase names with letters,
numbers and separators (`-`, `_`, `/`, `.`). Names and aliases must be unique.
Use playback flag names without `--`, plus `sample-rate`, `stereo-separation`
and `wav-format-ex`. Output paths, devices and playback control flags are not
profile settings. Unknown options, conflicting modes and inheritance cycles
are errors. Explicit `false` and `0` override inherited values; individual
environment and command-line settings still take precedence over the profile.

#### Player and platform

`--player` chooses tracker behavior. `--platform` chooses audio hardware.
List the available choices or inspect one by name without opening an audio device:

```text
gotracker platforms
gotracker platforms a500
gotracker players
gotracker players st3.21
```

Use `player/platform` wherever a profile name is accepted, including
`--profile`, `PLAYBACK_PROFILE` and YAML `extends`. Both parts accept aliases.
Exact preset names and aliases take precedence. Other combinations resolve
on demand and do not expand the preset list.

```text
gotracker profiles pt2/sb16
gotracker play --profile pt2/sb16 song.mod
gotracker play --player pt2 --platform sb16 song.mod
```

The player does not have to match the file format. For example:

```text
gotracker play --profile pt2/sb16 song.xm
gotracker play --profile st3/ess song.it
```

The first keeps XM notes and volume envelopes, with nearest-neighbor sampling
as the PT2 fallback and 16-bit SB16 output. The second keeps IT instruments,
filters and new-note actions, with ST3 tick timing, immediate volume changes
and ES1688 stereo output. Neither converts the song. Raw MOD periods and the S3M
channel assignments apply only to their own formats.

All PT2 players use fixed ProTracker stereo on every platform, including
`pt2/ess`. Channels 1 through 4 go **left, right, right, left**, and the
pattern repeats from channel 5. Instrument panning, pan commands, pan
envelopes and surround cannot move a voice. Stereo samples are mixed to
mono per voice before routing. `--stereo-separation` still controls the
final width. A single mono card combines both groups.

For mono AudioDrive playback, use `gotracker play --profile pt2/es488 song.xm`.
The ES488 combines both groups even on a stereo output device. `pt2/es688`
and `pt2/es1688` keep them separate. `ess` remains shorthand for `es1688`.

You can also replace just one part of a preset. These commands select the
same player and platform:

```text
gotracker play --player st3.21 --platform a500 song.s3m
gotracker play --profile st3/a500 song.s3m
gotracker play --profile st3/sb16 --platform a500 song.s3m
```

| Option | Choices |
| --- | --- |
| `--player` | `default`, `pt2`, `st3`, `ft2`, `it` or a release target from `gotracker players` |
| `--platform` | A single card or a rack such as `gus+sb16` or `4*covox`. Use `gotracker platforms` for aliases. |
| `--layout` | `mono`, `stereo` (default), `headphones`, `quad`, `5.1` or `7.1`. |
| `--channels` | Numeric alternative: `1`, `2`, `4`, `6` or `8`. |
| `--bass-feed` | Send a 120 Hz low-pass mix to LFE on 5.1 or 7.1. Off by default. |
| `--use-hardware-limits` | Keep the first four enabled PCM assignments on Amiga, or cap the physical voice budget at 32 on GUS. Off by default. |

Release targets select specific playback features, not complete emulations
of the original applications. Song decoding still follows the file format.

| Player | Replay features |
| --- | --- |
| `pt2.3d` (also `pt2.1a`, `pt2.3a`) | Shared PAL CIA tick clock and raw MOD periods. `pt2` keeps the default clock. |
| `st3.00`, `st3.01`, `st3.03` | Early slides, offset recall and AdLib portamento rules. No GUS pan commands. |
| `st3.20`, `st3.21` | GUS pan commands and channel defaults. `st3.20` ignores `SAx`; `st3` retains the existing SB Pro stereo-control extension. |
| `ft2.06` (also `ft2.04`), `ft2.09` (also `ft2.08`) | Two shared fractional-clock modes: immediate volume changes before 2.08, anti-click ramps from 2.08. `ft2` keeps the 2.10 preset. |
| `it106`, `it200`, `it204`, `it207`, `it210` | High offsets from 2.00, volume swing from 2.04, tempo slides from 2.07 and extended volume-column effects in 2.10. |
| `it212`, `it214`, `it214p3`, `it214p5` | Original nearest and linear presets, plus explicit patch targets for resonant macros and instrument filter controls. |
| `openmpt1.20`, `openmpt1.26`, `openmpt1.30`, `openmpt1.32` | Support for historical IT song portamento features and S3M offset and AdLib effects. |

ST3.21 on an Amiga is a simulated combination. By default, the S3M player
mixes up to 16 PCM channels in software and sends the 8-bit stereo or mono
mix through Paula. With `--use-hardware-limits`, the first four PCM channels
play directly through Paula in left, right, right, left order. A silent
channel does not give its slot to a later one. Neither mode plays AdLib.

```text
gotracker play --profile st3/a500 --use-hardware-limits song.s3m
```

The environment settings are `PLAYER`, `PLATFORM` and `USE_HARDWARE_LIMITS`.
Use `--use-hardware-limits=false` to override an inherited limit. On GUS,
a smaller `--max-physical-voices` budget still takes precedence.

#### PC sound cards

```text
gotracker platforms gus-max
gotracker play --player st3.21 --platform gus song.s3m
gotracker play --profile st3/pas16 song.s3m
gotracker play --player it214 --platform soundscape song.it
gotracker play --platform gus-pnp --use-hardware-limits song.xm
```

Use any card with any player. `st3/<platform>` uses the canonical card name.
The rates below are internal; they do not change the host output format.
Combinations without a historical driver model a port to the card's native
hardware, not its Sound Blaster compatibility mode.

| Platform | Digital audio | FM |
| --- | --- | --- |
| `gus`, `gus-max` | Gravis UltraSound Classic and MAX, GF1 stereo at 617,400 Hz divided by the configured voice count | None |
| `gus-pnp` | UltraSound Plug & Play, InterWave with sample RAM, 44.1 kHz stereo | None |
| `pas` | Media Vision Pro AudioSpectrum, 44.1 kHz 8-bit stereo | Dual OPL2 |
| `pas16` | Pro AudioSpectrum 16, 44.1 kHz 16-bit stereo | OPL3 |
| `sb1`, `sb2` | Sound Blaster 1.x and 2.0, 8-bit mono at about 21.7 and 43.5 kHz respectively | OPL2 |
| `sb-pro-1`, `sb-pro-2` | 8-bit stereo at about 21.7 kHz outside the ST3 driver | Dual OPL2 or OPL3 |
| `sb16` | 16-bit stereo at 44.1 kHz outside the ST3 driver | OPL3 |
| `awe32`, `awe64` | Sound Blaster AWE, 44.1 kHz 16-bit stereo | OPL3; approximates CQM on AWE64 |
| `adlib` | No digital audio; PCM-only modules are silent | OPL2 |
| `adlib-gold` | AdLib Gold 1000, 44.1 kHz 12-bit stereo | OPL3 |
| `wss`, `crystal` | Windows Sound System and Crystal CS4232, 48 kHz 16-bit stereo | OPL3-equipped boards |
| `es488` | ESS AudioDrive ES488, 12-bit mono (44.1 kHz assumed) | External OPL2 |
| `es688` | ESS AudioDrive ES688, 44.1 kHz 16-bit stereo | External OPL3 |
| `es1488` | ESS AudioDrive ES1488, assumed to use the ES488 mono PCM path | Stereo ESFM approximated by OPL3 |
| `ess`, `es1688` | ESS AudioDrive ES1688, 44.1 kHz 16-bit stereo | ESFM approximated by OPL3 |
| `es1868` | ESS AudioDrive, 16-bit stereo at 795,444 / 18 Hz (about 44,191 Hz) | ESFM approximated by OPL3 |
| `es1869`, `solo-1` | ESS AudioDrive or Solo-1, 48 kHz 16-bit stereo | ESFM approximated by OPL3 |
| `es1968`, `maestro`, `allegro` | ESS Maestro or Allegro, 48 kHz 16-bit stereo | None in the native PCM model |
| `soundscape` | Ensoniq Soundscape S-2000, 48 kHz 16-bit stereo | AdLib support approximated by OPL2 |
| `covox` | Covox Speech Thing, software-timed 22.05 kHz 8-bit mono | None |
| `disney` | Disney Sound Source, 7 kHz 8-bit mono | None |

ESS names that share a playback path are aliases. For example, `pt2/es1938`
selects the same 48 kHz path as `pt2/solo-1`. Use `gotracker platforms` for
the full list. `es1488` can play stereo FM over mono samples. `es1968` omits
driver-based FM, so a module with only AdLib instruments will be silent.
The models do not add spatial effects or emulate native ESFM patches.

ST3 on GUS uses the S3M pan table and `S8x`. The GF1 voice count comes
from the UltraClick field of ST3.10 and later songs (default 16, range
14 to 32). At 16 voices the rate is 38,587.5 Hz; at 32 it is 19,293.75 Hz.
MAX uses its GF1, not its recording codec. InterWave keeps 44.1 kHz.
`--interpolation` can override the linear default.

These models cover tracker audio, not card firmware, analog circuitry,
sample RAM management, EMU8000 sound banks or Soundscape OTTO ROMs.
Cards with the same PCM format and FM path can sound identical.

#### Multiple cards and speakers

Quote the card expression so the shell passes `*` literally. Use `N*card`
for repeated hardware and `+` for a mix of cards, up to eight in total.
`--platform` and YAML `platform` accept the same expression after the slash.
The rack feeds one output device or file. It does not open multiple devices.

```text
gotracker play --profile 'pt2/4*covox' --layout quad song.mod
gotracker play --profile 'st3/2*gus' --layout 5.1 song.s3m
gotracker play --profile 'st3/gus+sb16' --layout headphones song.s3m
gotracker play --profile 'it/2*gus+2*covox' --layout 7.1 --output file --output-file mix.wav song.it
gotracker play --profile 'it/4*sb16' --layout 7.1 --bass-feed song.it
```

One player advances the song. Channels cycle through cards in order, one
channel per card regardless of mono or stereo width. Past notes stay on their
original card. With four mono cards PT2 instead goes clockwise: front left,
front right, rear right, rear left, then repeats. Each card has its own PCM
clock, conversion and filter state, and FM where supported. Assign FM channels
to an FM-capable card. Each GF1 in a rack uses its assigned enabled PCM channel
count, clamped to 14 through 32, instead of the song-wide UltraClick value.

The first pair feeds the front, the second the rear, and the third the sides
on 7.1. Stereo cards stay paired. Mono cards pair up in order; a leftover mono
card feeds center, or both fronts without a center. A lone mono source feeds
all full-range speakers. Missing center, rear and side signals are derived
from available pairs. Extra pairs share the last available pair. The mixer
normalizes combined signals, then applies stereo separation to each pair.
Headphones use stereo crossfeed. LFE stays silent unless `--bass-feed` is set.

Quad files use front left, front right, rear left, rear right. Surround files
insert center and LFE after the fronts; 7.1 appends side left and side right.
Hardware output requires a driver that accepts the selected layout.

In a YAML profile, `card-map: [2, 1, 2]` assigns tracker channels 1, 2 and 3
to cards 2, 1 and 2. Both numbers start at one. Subsequent channels keep their
normal assignments. Replacing `platform` clears an inherited map. See
[profiles.example.yaml](profiles.example.yaml) for a mixed rack. `SPEAKER_LAYOUT`
and `BASS_FEED` set environment defaults. A CLI layout or channel count takes
precedence; conflicting counts at the same priority are rejected.

#### Scream Tracker 3

| Profile | AdLib synthesis | Sound Blaster PCM filter |
| --- | --- | --- |
| `st3/sb-pro-1` | Sound Blaster Pro 1.0: two OPL2 chips, one per side. Centered notes use both. | Follow the song. |
| `st3/sb-pro-2` (also `st3/sb-pro` and `st3`) | Sound Blaster Pro 2.0: nine mono AdLib channels on OPL3, stereo PCM. | Follow the song. |
| `st3/sb16` (also `st3/opl3`) | Sound Blaster 16: ST3.21's nine mono AdLib channels on OPL3. | Off. |
| `st3/a500`, `st3/a1200` | No AdLib hardware. | Off. |
| `st3/rhythm` | Mono OPL2 with percussion. | Follow the song. |

The Pro filter applies only to PCM in eligible Sound Blaster S3M songs
that request it. It never filters AdLib instruments.

`st3/sb16` targets the original Creative board using ST3.21's legacy
Sound Blaster driver at its default mixing speed. For S3M files it mixes
up to 16 PCM channels into an 8-bit stream. The song's master volume sets
the clipping range. The driver uses the L1-R8 channel assignments, not
GUS pan positions. The host output rate and bit depth are unchanged.

The SB16 ignores the Pro stereo switch. For stereo songs it plays the
alternating bytes as mono, not as a stereo pair. Use `--sbpro-stereo` for
emulators that honor that switch. Use `--player default` to replace ST3.21
while keeping the selected hardware. The older `--st3-driver=false` switch
keeps the preset's sampling and quirk choices but disables the ST3 mixer.

### Setting precedence

For each song, settings are applied in this order. Later layers override
only the choices they specify, including explicit `false` and zero values.

1. Playback machine defaults.
2. GoTracker defaults.
3. Format, song and instrument settings, including playlist entry values.
4. The selected playback profile.
5. Individual environment settings: home `.env`, working directory `.env`, then process environment.
6. Individual command-line flags.

Set `PLAYBACK_PROFILE=pt2/a500` for a persistent preset. `--profile` selects
a different preset without discarding individual environment settings.
For example, `INTERPOLATION=linear` overrides `--profile studio/cubic`, and
`--interpolation=sinc8` overrides both. Flag order does not matter.

### Manual overrides

Omit a flag to keep its inherited setting. For switches, use `--flag` or
`--flag=true` to enable and `--flag=false` to disable. For example, keep
the A500 sound but use normal MOD note conversion:

```text
gotracker play --profile pt2/a500 --raw-mod-periods=false song.mod
```

For environment variables, drop `--`, capitalize the name and replace
hyphens with underscores: `RAW_MOD_PERIODS=false`.

#### Sample playback

| Flag | Effect |
| --- | --- |
| `--interpolation` | `song` follows instrument and song settings, with `sinc8lp` as the default fallback. Force `nearest`, `linear`, `cubic`, `sinc8lp` or `sinc8`. |
| `--cubic-interpolation` | Shortcut: `true` selects cubic, `false` selects linear. Use only one interpolation flag per layer. |
| `--paula` | Override the Paula model on an Amiga platform or eligible MOD: `off`, `auto`, `a500`, `a1200` or `unfiltered`. This does not change the platform. |
| `--raw-mod-periods` | Preserve exact MOD pitches, including those between standard notes. Independent of Paula. |

An interpolation choice overrides Paula from a lower layer. Set both together
to use Paula on eligible MODs and interpolation elsewhere, for example
`--paula=a500 --interpolation=cubic`. With ST3 software mixing on an Amiga,
interpolation acts on individual samples before the mixed signal reaches Paula.

#### Mixing and synthesis

| Flag | Effect |
| --- | --- |
| `--mix-profile` | Select panning: `song`, `compatible`, `ft2`, `soft-balance`, `original` or `equal-power`. |
| `--soft-panning` | Select the `original` mix with soft balance on or off. |
| `--sbpro-stereo` | With ST3.21 on Sound Blaster hardware, decode the Pro stereo signal for songs that request stereo. |
| `--opl3` | Select the OPL3 chip for S3M AdLib instruments (default). The ST3 driver uses its first nine channels in mono. |
| `--dual-opl2` | Use independent left and right OPL2 chips, with nine voices per side. |
| `--opl2-rhythm` | Use mono OPL2 with S3M percussion. |
| `--sound-blaster-filter` | Force the low-pass filter on or off for eligible S3M PCM, regardless of the song header. |
| `--song-reverb` | Force reverb on or off instead of following channel effects. |
| `--song-reverb-depth` | Set reverb depth from `1` to `16`. Use `0` for the default. |

Enable only one FM mode per layer. Enabling one replaces an inherited mode
without changing the PCM filter. With all three off, playback uses mono OPL2.
For example, use `--opl3=false` with the default profile or `--dual-opl2=false`
with `st3/sb-pro-1`.

#### Tracker behavior

| Flag | Effect |
| --- | --- |
| `--quirks` | Use `song` for format defaults, `none` to disable quirks, or a tracker ID from `gotracker play --help`. |
| `--linear-slides` | Override the IT or XM song's linear pitch slide setting. |
| `--previous-period-uses-modified-period` | Remember the pitch after effects at the end of each row instead of the base pitch. |
| `--porta-to-note-uses-modified-period` | Calculate each portamento step from the pitch after effects instead of the base pitch. |
| `--skip-muted-effects` | Ignore effects on muted channels. |
| `--ft2-extended-zero-speed` | Treat XM `F00` as 65,536 ticks per row instead of ignoring it. |
| `--it-enable-nna` | Apply IT New Note Actions when a new note replaces a playing note. |
| `-l`, `--loop-song` | Repeat the selected song during single-file playback. Off by default. |
| `-L`, `--loop-playlist` | Restart the playlist after the last entry, even for one file. |
| `--it-all-subsongs` | Play all IT subsongs in sequence instead of just the selected song. |

`--starting-order`, `--starting-row`, `--bpm` and `--tempo` also override
YAML playlist entries. Use a negative value to restore the song's default.

#### Rendering, display and timing

| Flag | Effect |
| --- | --- |
| `--max-physical-voices` | Limit the number of voices rendered at once. Use `0` for no limit. |
| `--it-long` | Show the long IT channel display. |
| `--skip-row-text` | Skip row text unless tracing. Enabled by default for offline exports. |
| `--legacy-ppq` | Derive plugin timing from sample position and current tempo instead of accumulated beats. |

Playback profiles apply to the whole playlist. They do not select an output
device or authorize external routes. Use `--route-profile` separately for routing.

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
  The stock `FX_PARAM_VALUE` path uses `fxparam`. Give the target FX a unique
  name. If selecting the same track does not refresh its identity, run
  REAPER's **Control surface: Refresh all surfaces** action (41743) during
  each connection and after automation to request feedback.
* Carla: match `device` to the engine's OSC name and `rack` to the current
  plugin ID. `set_parameter_value` takes an integer and float; `set_program`
  takes an integer. Verify the rack order yourself before starting. Use the
  UDP port shown by Carla, not the TCP control port. The continuous rack
  commonly exposes `Carla:events-in` for MIDI. Confirm the actual port names
  and parameter and program ranges before approval.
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

## Repeats and IT subsongs

With `--loop-song`, GoTracker follows the song's jumps and restart position.
YAML playlists honor explicit loop counts for each entry. File exports
ignore song and playlist repeats.

In a YAML playlist, `fadeout: {length: 12}` adds 12 tracker ticks after
the entry reaches its natural end or its explicit `end` position, following
any applicable repeats. The current voices continue at the ending tempo
without starting another row. Gain falls smoothly to silence before the
next entry starts at normal gain. This applies to playback and file export.
Omit `fadeout` or set `length: 0` to keep the original ending.

Use `-o` to start at a particular order. With `--it-all-subsongs`, playback
continues at the first unplayed IT order after each ending. An explicit
`--loop-song` repeats the selected song instead. To repeat the whole
sequence, use `--loop-playlist`:

```text
gotracker play --it-all-subsongs --loop-playlist song.it
```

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
