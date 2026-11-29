/**
 * The store is a thin shell over the reducer, so the one thing worth testing
 * here is the thing the reducer cannot see: opening another session resets
 * the state. Zustand merges what `set` is given, so a field the reset leaves
 * out keeps the previous session's value and the status bar goes on
 * describing a session that is no longer on screen.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { EikaEvent } from "@/api/events";
import { useSessionStore } from "@/features/session/store";
import { items, newTranscript } from "@/features/session/transcript";

/** image is an attachment in the composer. */
const image = { id: "i1", name: "a.png", mediaType: "image/png", data: "AAAA", size: 3 };

/** ended is the turn.end of a turn that measured something and stopped short. */
const ended: EikaEvent = {
  type: "turn.end",
  topic: "session:s1",
  time: "2026-01-01T00:00:00Z",
  payload: {
    run_id: "r1",
    stop_reason: "length",
    usage: {
      input_tokens: 100,
      output_tokens: 10,
      total_tokens: 110,
      cached_tokens: null,
      prefilled_tokens: null,
      reasoning_tokens: null,
    },
    context: {
      input_tokens: 100,
      output_tokens: 10,
      total_tokens: 110,
      cached_tokens: null,
      prefilled_tokens: null,
      reasoning_tokens: null,
    },
    generation_ms: 1000,
    context_window: 400_000,
  },
};

describe("opening a session", () => {
  beforeEach(() => {
    useSessionStore.setState({
      ...newTranscript(""),
      model: "",
      draft: "",
      draftImages: [],
      parked: {},
    });
  });

  it("leaves nothing of the session that was open", () => {
    const store = useSessionStore.getState();
    store.open("s1");
    store.apply(ended);
    store.chooseModel("gpt-5");
    store.editImages([image]);
    expect(useSessionStore.getState().meter?.runId).toBe("r1");

    store.open("s2");

    // Every field the previous session set has to be gone, not just the ones
    // the empty state happens to name.
    const after = useSessionStore.getState();
    expect(after.sessionId).toBe("s2");
    expect(after.meter).toBeUndefined();
    expect(after.stopReason).toBeUndefined();
    expect(after.model).toBe("");
    expect(after.draft).toBe("");
    expect(after.draftImages).toEqual([]);
  });

  it("keeps a session's draft, images and model for when it opens again", () => {
    const store = useSessionStore.getState();
    store.open("home");
    store.edit("an unsent message");
    store.editImages([image]);
    store.chooseModel("gpt-5");

    store.open("subagent");
    expect(useSessionStore.getState().draft).toBe("");
    store.edit("not the home draft");
    store.open("home");

    const back = useSessionStore.getState();
    expect(back.draft).toBe("an unsent message");
    expect(back.draftImages).toEqual([image]);
    expect(back.model).toBe("gpt-5");
    store.open("subagent");
    expect(useSessionStore.getState().draft).toBe("not the home draft");
  });

  it("keeps the transcript when the session that is open opens again", () => {
    const store = useSessionStore.getState();
    store.open("s1");
    store.apply(ended);
    store.open("s1");
    expect(useSessionStore.getState().meter?.runId).toBe("r1");
  });
});

describe("rewinding", () => {
  beforeEach(() => {
    useSessionStore.setState({
      ...newTranscript(""),
      model: "",
      draft: "",
      draftImages: [],
      parked: {},
    });
  });

  it("drops the transcript and asks for the path again", () => {
    const store = useSessionStore.getState();
    store.open("s1");
    store.apply(ended);
    store.chooseModel("gpt-5");
    store.edit("the message being rewound");
    store.editImages([image]);

    useSessionStore.getState().rewound();

    // The entries the head no longer reaches must go, and a replay from the
    // start is what puts the branch that is current back on screen.
    const after = useSessionStore.getState();
    expect(after.sessionId).toBe("s1");
    expect(after.committed).toEqual([]);
    expect(after.lastEntryId).toBe("");
    expect(after.meter).toBeUndefined();
    expect(after.needsReplay).toBe(true);
    // What the user is about to send, and the model they chose, are not the
    // transcript and stay.
    expect(after.draft).toBe("the message being rewound");
    expect(after.draftImages).toEqual([image]);
    expect(after.model).toBe("gpt-5");
  });
});

describe("streamed text", () => {
  const event = (type: EikaEvent["type"], payload: unknown): EikaEvent => ({
    type,
    topic: "session:s1",
    time: "2026-01-01T00:00:00Z",
    payload,
  });
  const delta = (text: string) => event("message.delta", { run_id: "r1", text });

  beforeEach(() => {
    vi.useFakeTimers();
    useSessionStore.setState({ ...newTranscript(""), parked: {} });
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("applies deltas once per frame, and any other event settles them first", () => {
    const store = useSessionStore.getState();
    store.open("s1");
    let changes = 0;
    const unsubscribe = useSessionStore.subscribe(() => {
      changes += 1;
    });

    store.apply(delta("Hel"));
    store.apply(delta("lo "));
    store.apply(delta("there"));
    expect(changes).toBe(0);
    vi.advanceTimersByTime(1000);
    expect(changes).toBe(1);

    // A tool call arrives between two runs of prose: the first run is complete
    // before the call, and the second is a message of its own after it.
    store.apply(delta(", and"));
    store.apply(event("tool.call", { run_id: "r1", call_id: "c1", name: "bash", arguments: {} }));
    store.apply(delta("done"));
    vi.advanceTimersByTime(1000);
    unsubscribe();

    expect(items(useSessionStore.getState())).toMatchObject([
      { kind: "assistant", text: "Hello there, and", streaming: false },
      { kind: "tool", callId: "c1" },
      { kind: "assistant", text: "done", streaming: true },
    ]);
  });
});
