/**
 * The streaming state of the session that is open. It is a thin Zustand shell
 * around the pure reducers in `liveEvents.ts` and `entries.ts`: the store owns which session is
 * open and nothing else, so the folding rules stay testable on their own.
 */

import { create } from "zustand";

import type { EikaEvent } from "@/api/events";
import type { Entry, SessionOutline } from "@/api/types";
import type { DraftImage } from "@/features/session/attachments";
import { applyEntries, applyOutline } from "@/features/session/entries";
import { applyEvent } from "@/features/session/liveEvents";
import { newTranscript } from "@/features/session/transcript";
import type { TranscriptState } from "@/features/session/transcript";

/**
 * batchedTypes are the events that only append streamed text. A model writes
 * them many times a second, so each one is held until the next frame and the
 * whole run of them is folded in by one state change. Every other event ends
 * the run first, which keeps the order the connection delivered.
 */
const batchedTypes: ReadonlySet<string> = new Set([
  "message.delta",
  "reasoning.delta",
  "tool.output",
]);

/**
 * hiddenFlushMs is how long a hidden tab holds a delta. A browser pauses
 * animation frames there, and the timer, which it only slows, is what keeps
 * the transcript from falling behind until the tab comes back.
 */
const hiddenFlushMs = 250;

/** Composing is what a session's composer holds: its model choice, its draft and the draft's images. */
type Composing = { model: string; draft: string; draftImages: DraftImage[] };

const noComposing: Composing = { model: "", draft: "", draftImages: [] };

/** SessionStore is the open session's transcript and the ways it changes. */
export type SessionStore = TranscriptState & {
  /**
   * model is the model this session's next run uses, empty for the default.
   * It is here rather than in the session view because `open` parks it with
   * the draft when another session opens, and restores it on return.
   */
  model: string;
  /**
   * draft is the text in the composer. It is in the store rather than in the
   * composer because rewinding to a message puts that message back in the box
   * for editing, and the two are not each other's parents.
   */
  draft: string;
  /** draftImages are the images attached in the composer, kept beside draft for the same reason. */
  draftImages: DraftImage[];
  /**
   * parked is what the composer of each session that is not open holds, so
   * that watching another session (a subagent in Activity) and coming back
   * leaves an unsent message and its images where they were.
   */
  parked: Record<string, Composing>;
  /**
   * open points the store at a session, discarding the previous one's
   * transcript and parking its composer state for when it opens again.
   */
  open: (sessionId: string) => void;
  /** edit replaces the composer's text. */
  edit: (draft: string) => void;
  /** editImages replaces the composer's images. */
  editImages: (images: DraftImage[]) => void;
  /**
   * rewound discards the transcript and asks for the session's path again.
   * Moving the head makes the entries after it no longer part of the
   * conversation, and a replay only ever adds: without this the abandoned
   * branch stays on screen and the next turn reads as continuing it.
   */
  rewound: () => void;
  /** chooseModel points this session's next run at a model. */
  chooseModel: (model: string) => void;
  /**
   * apply folds one stream event in. A streamed-text delta waits for the next
   * animation frame; any other event, and any other action, applies the
   * waiting deltas first, so events take effect in the order they arrived.
   */
  apply: (e: EikaEvent) => void;
  /** flush folds in the deltas that are waiting for the next frame. */
  flush: () => void;
  /** addEntries merges stored pages into the transcript. */
  addEntries: (sessionId: string, entries: Entry[], completed?: readonly string[]) => void;
  /** setOutline removes entries outside the current branch from the view. */
  setOutline: (sessionId: string, outline: SessionOutline) => void;
  /** replayRequested records that the replay the state asked for is on its way. */
  replayRequested: () => void;
  /** replayNeeded asks for a catch-up, for a reconnect that lost live events. */
  replayNeeded: () => void;
  /** dismissQuestion drops a question the user has just answered. */
  dismissQuestion: (questionId: string) => void;
  /** dismissElicitation drops a request for input the user has just answered. */
  dismissElicitation: (elicitationId: string) => void;
};

export const useSessionStore = create<SessionStore>((rawSet) => {
  let waiting: EikaEvent[] = [];
  let cancelWaiting: (() => void) | undefined;

  const flush = () => {
    cancelWaiting?.();
    cancelWaiting = undefined;
    if (waiting.length === 0) return;
    const batch = waiting;
    waiting = [];
    rawSet((state) => batch.reduce<TranscriptState>((next, e) => applyEvent(next, e), state));
  };

  // Every action that changes the state starts by settling the deltas that
  // were delivered before it.
  const set = (
    partial: Partial<SessionStore> | ((state: SessionStore) => Partial<SessionStore>),
  ) => {
    flush();
    rawSet(partial);
  };

  const wait = (e: EikaEvent) => {
    waiting.push(e);
    if (cancelWaiting !== undefined) return;
    const frame =
      typeof requestAnimationFrame === "function" ? requestAnimationFrame(flush) : undefined;
    const timer = setTimeout(flush, hiddenFlushMs);
    cancelWaiting = () => {
      if (frame !== undefined) cancelAnimationFrame(frame);
      clearTimeout(timer);
    };
  };

  return {
    ...newTranscript(""),
    model: "",
    draft: "",
    draftImages: [],
    parked: {},
    open: (sessionId) => {
      set((state) => {
        if (state.sessionId === sessionId) return state;
        const { [sessionId]: restored, ...others } = state.parked;
        const leaving: Composing = {
          model: state.model,
          draft: state.draft,
          draftImages: state.draftImages,
        };
        const empty =
          leaving.model === "" && leaving.draft === "" && leaving.draftImages.length === 0;
        return {
          ...newTranscript(sessionId),
          ...(restored ?? noComposing),
          parked:
            state.sessionId === "" || empty ? others : { ...others, [state.sessionId]: leaving },
        };
      });
    },
    edit: (draft) => {
      set({ draft });
    },
    editImages: (draftImages) => {
      set({ draftImages });
    },
    rewound: () => {
      set((state) => ({
        ...newTranscript(state.sessionId),
        revision: state.revision + 1,
        model: state.model,
        draft: state.draft,
        draftImages: state.draftImages,
        needsReplay: true,
      }));
    },
    chooseModel: (model) => {
      set({ model });
    },
    apply: (e) => {
      if (batchedTypes.has(e.type)) {
        wait(e);
        return;
      }
      set((state) => applyEvent(state, e));
    },
    flush,
    addEntries: (sessionId, entries, completed) => {
      set((state) =>
        state.sessionId === sessionId ? applyEntries(state, entries, completed) : state,
      );
    },
    setOutline: (sessionId, outline) => {
      set((state) => (state.sessionId === sessionId ? applyOutline(state, outline) : state));
    },
    replayRequested: () => {
      set({ needsReplay: false });
    },
    replayNeeded: () => {
      set({ needsReplay: true });
    },
    dismissQuestion: (questionId) => {
      set((state) => ({ questions: state.questions.filter((q) => q.id !== questionId) }));
    },
    dismissElicitation: (elicitationId) => {
      set((state) => ({
        elicitations: state.elicitations.filter((x) => x.id !== elicitationId),
      }));
    },
  };
});
