// Fixture for testing VST plugin behavior

typedef __int64 Word;
typedef struct Effect Effect;
typedef Word (*Callback)(Effect *, int, int, Word, void *, float);
typedef void (*ProcessAudio)(Effect *, float **, float **, int);

enum EffectOpcode {
    EFFECT_SET_PROGRAM = 2,
    EFFECT_OPEN_EDITOR = 14,
    EFFECT_SET_CHUNK = 24,
    EFFECT_PROCESS_EVENTS = 25,
    EFFECT_GET_CATEGORY = 35,
    EFFECT_GET_TAIL_SIZE = 52,
    EFFECT_NEXT_SHELL_PLUGIN = 70,

    TEST_EFFECT_SIZE = 1000,
    TEST_ROUND_TRIP = 1001
};

enum HostOpcode {
    HOST_CURRENT_ID = 2,
    HOST_GET_TIME = 7,
    HOST_PROCESS_EVENTS = 8,
    HOST_SIZE_WINDOW = 15,

    TEST_HOST_CALLBACK = 1234
};

enum EffectFlags {
    HAS_EDITOR = 1 << 0,
    CAN_REPLACE = 1 << 4,
    IS_SYNTH = 1 << 8
};

struct Effect {
    int magic;
    Callback dispatch;
    ProcessAudio process;
    void (*setParameter)(Effect *, int, float);
    float (*getParameter)(Effect *, int);

    int programs;
    int parameters;
    int inputs;
    int outputs;
    int flags;
    Word reserved[2];

    int initialDelay;
    int realQualities;
    int offlineQualities;
    float ratio;
    void *object;
    void *user;
    unsigned int id;
    unsigned int version;

    ProcessAudio processReplacing;
    void (*processDoubleReplacing)(Effect *, double **, double **, int);
    char future[56];
};

typedef struct {
    double samplePosition;
    double sampleRate;
    double nanoseconds;
    double ppqPosition;
    double tempo;
} TimeInfo;

typedef struct {
    int type;
    int byteSize;
    int deltaFrames;
    int flags;
} EventHeader;

typedef struct {
    EventHeader header;
    int noteLength;
    int noteOffset;
    unsigned char data[4];
} MidiEvent;

typedef struct {
    int count;
    Word reserved;
    const EventHeader *events[];
} EventList;

int _fltused = 0;

static Callback host;
static float gain;
static int noteOn;

#ifdef SHELL
enum {
    SHELL_CATEGORY = 10,
    SHELL_CHILD_ID = 17
};

static Word nextShellPlugin(char *name) {
    static int childListed;
    if (childListed) {
        return 0;
    }

    childListed = 1;
    name[0] = 'A';
    return SHELL_CHILD_ID;
}
#endif

static void updateNoteState(const EventList *list) {
    enum { MIDI_EVENT = 1, NOTE_ON = 0x90 };

    for (int index = 0; index < list->count; index++) {
        const EventHeader *event = list->events[index];
        if (event->type != MIDI_EVENT) {
            continue;
        }

        const MidiEvent *message = (const MidiEvent *)event;
        noteOn = message->data[0] == NOTE_ON;
    }
}

static Word dispatch(Effect *effect, int opcode, int index, Word value, void *data, float option) {
    switch (opcode) {
    case EFFECT_SET_PROGRAM:
        gain = (float)value;
        return 1;

    case EFFECT_SET_CHUNK:
        if (value == sizeof(gain)) {
            gain = *(const float *)data;
            return 1;
        }
#ifdef PROXY
        return -1;
#else
        return 1;
#endif

    case EFFECT_PROCESS_EVENTS:
        updateNoteState(data);
        return host(effect, HOST_PROCESS_EVENTS, 0, 0, data, 0);

    case EFFECT_OPEN_EDITOR:
        host(effect, HOST_SIZE_WINDOW, 320, 240, 0, 0);
        return 0;

    case EFFECT_GET_TAIL_SIZE:
        return 32;

#ifdef SHELL
    case EFFECT_GET_CATEGORY:
        return SHELL_CATEGORY;

    case EFFECT_NEXT_SHELL_PLUGIN:
        return nextShellPlugin(data);
#endif

    case TEST_EFFECT_SIZE:
        return sizeof(Effect);

    case TEST_ROUND_TRIP:
        return host(effect, TEST_HOST_CALLBACK, index, value, data, option);

    default:
        return 1;
    }
}

static void setParameter(Effect *effect, int index, float value) {
    gain = value;
}

static float getParameter(Effect *effect, int index) {
    return gain;
}

static void processReplacing(Effect *effect, float **inputs, float **outputs, int frames) {
    const TimeInfo *time = (const TimeInfo *)host(effect, HOST_GET_TIME, 0, 0, 0, 0);
    if (!time || time->tempo != 125.0) {
        return;
    }

    for (int frame = 0; frame < frames; frame++) {
        float sample = effect->inputs ? inputs[0][frame] : (float)noteOn;
        outputs[0][frame] = sample * gain;
    }

#ifdef PROXY
    effect->outputs = 0;
#endif
}

static Effect fixture = {
    .magic = 0x56737450,
    .dispatch = dispatch,
    .setParameter = setParameter,
    .getParameter = getParameter,
    .programs = 2,
    .parameters = 1,
    .inputs = 1,
    .outputs = 1,
    .flags = CAN_REPLACE,
    .ratio = 1.0f,
    .id = 0x47544658,
    .version = 1,
    .processReplacing = processReplacing
};

__declspec(dllexport) Effect *VSTPluginMain(Callback callback) {
    host = callback;

#ifdef REFUSE
    return 0;
#endif

    gain = 1.0f;

#ifdef SHELL
    if (callback(0, HOST_CURRENT_ID, 0, 0, 0, 0) == SHELL_CHILD_ID) {
        fixture.id = SHELL_CHILD_ID;
    }
#endif

#ifdef INSTRUMENT
    fixture.flags = CAN_REPLACE | HAS_EDITOR | IS_SYNTH;
    fixture.inputs = 0;
#endif

    return &fixture;
}