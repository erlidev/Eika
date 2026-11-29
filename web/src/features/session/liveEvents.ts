/**
 * The live half of the transcript reducer: it folds the events of a turn in
 * flight (`turn.start`, `message.delta`, `tool.*`, `turn.end`, ...) into
 * `TranscriptState.live`. `applyEvent` is the one entry point; the stored half
 * is in `entries.ts` and the state both fold into is in `transcript.ts`.
 */

import { payloadOf } from "@/api/events";
import type { EikaEvent, Timings, TurnProgress } from "@/api/events";
import type { Elicitation, Question } from "@/api/types";
import { applySessionMessage } from "@/features/session/entries";
import { findTool, replaceAt } from "@/features/session/transcript";
import type {
  CompactionItem,
  Meter,
  TranscriptItem,
  TranscriptState,
} from "@/features/session/transcript";

/**
 * applyEvent folds one stream event into the transcript. An event for another
 * session, or one this build has no rule for, returns the state unchanged.
 */
export function applyEvent(state: TranscriptState, e: EikaEvent): TranscriptState {
  switch (e.type) {
    case "turn.start":
      return applyTurnStart(state, e);
    case "message.delta":
      return applyDelta(state, e);
    case "reasoning.delta":
      return applyReasoning(state, e);
    case "message.reset":
      return applyReset(state, e);
    case "tool.call":
      return applyToolCall(state, e);
    case "tool.output":
      return applyToolOutput(state, e);
    case "tool.result":
      return applyToolResult(state, e);
    case "turn.progress":
      return applyProgress(state, e);
    case "turn.end":
      return applyTurnEnd(state, e);
    case "run.error":
      return applyRunError(state, e);
    case "question.asked":
      return applyQuestion(state, e);
    case "mcp.elicitation":
      return applyElicitation(state, e);
    case "session.message":
      return applySessionMessage(state, e);
    case "compaction.start":
      return applyCompactionStart(state, e);
    case "compaction.end":
      return applyCompactionEnd(state, e);
    case "bus.dropped":
      return applyDropped(state, e);
    default:
      return state;
  }
}

function applyTurnStart(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "turn.start");
  if (!p) return state;
  const live = state.live.slice();
  const images = p.images ?? [];
  if (p.message !== "" || images.length > 0) {
    live.push({ kind: "user", key: `${p.run_id}:user`, runId: p.run_id, text: p.message, images });
  }
  return {
    ...state,
    live,
    activeTurnId: p.run_id,
    stopReason: undefined,
    sealedTurns:
      state.activeTurnId !== "" &&
      state.activeTurnId !== p.run_id &&
      !state.sealedTurns.includes(state.activeTurnId)
        ? [...state.sealedTurns, state.activeTurnId]
        : state.sealedTurns,
    needsReplay:
      state.needsReplay || (state.activeTurnId !== "" && state.activeTurnId !== p.run_id),
  };
}

function applyDelta(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "message.delta");
  if (!p) return state;
  // Deltas accumulate into the turn's current assistant message, which is the
  // last live item when it is still streaming and a new one otherwise: a tool
  // call between two runs of prose starts a fresh paragraph.
  const last = state.live.at(-1);
  if (last?.kind === "assistant" && last.runId === p.run_id && last.streaming) {
    return {
      ...state,
      live: replaceAt(state.live, state.live.length - 1, { ...last, text: last.text + p.text }),
    };
  }
  // Prose that begins closes the reasoning that preceded it.
  const live = seal(state.live);
  const key = `${p.run_id}:assistant:${String(live.length)}`;
  return {
    ...state,
    live: [...live, { kind: "assistant", key, runId: p.run_id, text: p.text, streaming: true }],
  };
}

/**
 * applyReasoning accumulates the model's thinking into the turn's current
 * reasoning block, starting a new one when anything else came between.
 */
function applyReasoning(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "reasoning.delta");
  if (!p) return state;
  const last = state.live.at(-1);
  if (last?.kind === "reasoning" && last.runId === p.run_id && last.streaming) {
    return {
      ...state,
      live: replaceAt(state.live, state.live.length - 1, { ...last, text: last.text + p.text }),
    };
  }
  const live = seal(state.live);
  const key = `${p.run_id}:reasoning:${String(live.length)}`;
  return {
    ...state,
    live: [...live, { kind: "reasoning", key, runId: p.run_id, text: p.text, streaming: true }],
  };
}

/** meterOf folds one measurement into the status bar's meter. */
function meterOf(p: TurnProgress, live: boolean): Meter {
  return {
    runId: p.run_id,
    context: p.context,
    usage: p.usage,
    generationMs: p.generation_ms,
    contextWindow: p.context_window,
    live,
    source: "live",
    ...(p.timings === undefined ? {} : { timings: p.timings }),
  };
}

/**
 * timeLive stamps a measurement onto the message it describes: the prose the
 * turn is writing now. A model call that produced only tool calls has no
 * message on screen, and a call whose prose a tool already closed is no longer
 * the one being timed, so only a block still streaming takes the numbers.
 */
function timeLive(
  live: TranscriptItem[],
  runId: string,
  timings: Timings | undefined,
): TranscriptItem[] {
  if (timings === undefined) return live;
  for (let i = live.length - 1; i >= 0; i -= 1) {
    const item = live[i];
    if (item?.kind !== "assistant" || item.runId !== runId || !item.streaming) continue;
    return replaceAt(live, i, { ...item, timings });
  }
  return live;
}

function applyProgress(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "turn.progress");
  if (!p) return state;
  return { ...state, live: timeLive(state.live, p.run_id, p.timings), meter: meterOf(p, true) };
}

/**
 * applyReset drops the text of a model attempt that failed and is about to be
 * retried. Only the turn's own streaming prose goes: a tool call the attempt
 * already made is a fact of the session, not of the attempt.
 */
function applyReset(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "message.reset");
  if (!p) return state;
  const live = state.live.filter(
    (item) =>
      !(
        (item.kind === "assistant" || item.kind === "reasoning") &&
        item.runId === p.run_id &&
        item.streaming
      ),
  );
  const next = live.length === state.live.length ? { ...state } : { ...state, live };
  // A retry starts a new response clock and usage counter, so what the
  // failed attempt measured describes nothing that is still on screen.
  if (next.meter?.runId === p.run_id) delete next.meter;
  return next;
}

/**
 * seal closes the streaming block at the tail of a list. Prose and reasoning
 * both stream, and either ends when anything else in the turn begins.
 */
function seal(list: TranscriptItem[]): TranscriptItem[] {
  const last = list.at(-1);
  if ((last?.kind === "assistant" || last?.kind === "reasoning") && last.streaming) {
    return replaceAt(list, list.length - 1, { ...last, streaming: false });
  }
  return list;
}

function applyToolCall(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "tool.call");
  if (!p) return state;
  const live = seal(state.live);
  if (findTool(live, p.call_id) >= 0) return { ...state, live };
  // The two events race: a tool that finishes before its call event is
  // dispatched would otherwise lose its content and its error flag.
  const result = state.toolResults[p.call_id];
  return {
    ...state,
    live: [
      ...live,
      {
        kind: "tool",
        key: p.call_id,
        runId: p.run_id,
        callId: p.call_id,
        name: p.name,
        arguments: p.arguments,
        output: "",
        isError: result?.isError ?? false,
        removed: result?.removed ?? 0,
        done: result !== undefined,
        ...(result === undefined
          ? {}
          : { content: result.content, details: result.details, durationMs: result.durationMs }),
      },
    ],
  };
}

function applyToolOutput(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "tool.output");
  if (!p) return state;
  const index = findTool(state.live, p.call_id);
  const item = state.live[index];
  if (index < 0 || item?.kind !== "tool") return state;
  return {
    ...state,
    live: replaceAt(state.live, index, { ...item, output: item.output + p.text }),
  };
}

function applyToolResult(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "tool.result");
  if (!p) return state;
  // A finished call answers any question it was blocked on, and ends any
  // request of its server for input.
  const questions = state.questions.filter((q) => q.call_id !== p.call_id);
  const elicitations = state.elicitations.filter((x) => x.call_id !== p.call_id);
  const toolResults = {
    ...state.toolResults,
    [p.call_id]: {
      name: p.name,
      content: p.content,
      isError: p.is_error,
      details: p.details,
      durationMs: p.duration_ms,
      removed: p.removed ?? 0,
    },
  };
  const index = findTool(state.live, p.call_id);
  const item = state.live[index];
  if (index < 0 || item?.kind !== "tool") {
    return { ...state, questions, elicitations, toolResults };
  }
  return {
    ...state,
    questions,
    elicitations,
    toolResults,
    live: replaceAt(state.live, index, {
      ...item,
      name: p.name,
      content: p.content,
      isError: p.is_error,
      details: p.details,
      durationMs: p.duration_ms,
      removed: p.removed ?? 0,
      done: true,
    }),
  };
}

function applyTurnEnd(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "turn.end");
  if (!p) return state;
  return {
    ...state,
    live: seal(timeLive(state.live, p.run_id, p.timings)),
    activeTurnId: state.activeTurnId === p.run_id ? "" : state.activeTurnId,
    meter: meterOf(p, false),
    stopReason: p.stop_reason,
    // The turn's entries are written now; a replay fetches them and replaces
    // the live items this turn built.
    sealedTurns: state.sealedTurns.includes(p.run_id)
      ? state.sealedTurns
      : [...state.sealedTurns, p.run_id],
    needsReplay: true,
  };
}

function applyRunError(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "run.error");
  if (!p) return state;
  const meter = state.meter?.runId === p.run_id ? { ...state.meter, live: false } : state.meter;
  return {
    ...state,
    live: [
      ...seal(state.live),
      {
        kind: "error",
        key: `${p.run_id}:error:${String(state.live.length)}`,
        runId: p.run_id,
        message: p.message,
        retryable: p.retryable,
      },
    ],
    activeTurnId: state.activeTurnId === p.run_id ? "" : state.activeTurnId,
    ...(meter === undefined ? {} : { meter }),
    sealedTurns: state.sealedTurns.includes(p.run_id)
      ? state.sealedTurns
      : [...state.sealedTurns, p.run_id],
    needsReplay: true,
  };
}

function applyQuestion(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "question.asked");
  if (!p) return state;
  if (state.questions.some((q) => q.id === p.question_id)) return state;
  const question: Question = {
    id: p.question_id,
    session_id: p.session_id,
    run_id: p.run_id,
    call_id: p.call_id,
    question: p.question,
    allow_free_text: p.allow_free_text,
    asked_at: e.time,
    ...(p.options ? { options: p.options } : {}),
  };
  return { ...state, questions: [...state.questions, question] };
}

function applyElicitation(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "mcp.elicitation");
  if (!p) return state;
  if (state.elicitations.some((x) => x.id === p.elicitation_id)) return state;
  const elicitation: Elicitation = {
    id: p.elicitation_id,
    session_id: p.session_id,
    run_id: p.run_id,
    call_id: p.call_id,
    server: p.server,
    mode: p.mode,
    message: p.message,
    asked_at: e.time,
    ...(p.requested_schema === undefined ? {} : { requested_schema: p.requested_schema }),
    ...(p.url === undefined ? {} : { url: p.url }),
  };
  return { ...state, elicitations: [...state.elicitations, elicitation] };
}

function applyCompactionStart(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "compaction.start");
  if (!p) return state;
  const live = seal(state.live);
  const item: CompactionItem = {
    kind: "compaction",
    key: `${p.run_id}:compaction:${String(live.length)}`,
    runId: p.run_id,
    reason: p.reason,
    tokensBefore: p.tokens_before,
    summary: "",
    running: true,
  };
  return { ...state, live: [...live, item] };
}

/**
 * applyCompactionEnd finishes the compaction the run started. One that
 * succeeded is stored: a compaction that is a run of its own is sealed so the
 * replay brings its entry, and one inside a turn arrives with the turn's
 * entries when the turn ends. The meter goes, because what it measured is a
 * context the next request no longer sends.
 */
function applyCompactionEnd(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "compaction.end");
  if (!p) return state;
  let index = -1;
  for (let i = state.live.length - 1; i >= 0; i -= 1) {
    const item = state.live[i];
    if (item?.kind === "compaction" && item.runId === p.run_id && item.running) {
      index = i;
      break;
    }
  }
  const current = state.live[index];
  if (index < 0 || current?.kind !== "compaction") return state;
  const failed = p.error !== undefined && p.error !== "";
  const done: CompactionItem = {
    ...current,
    running: false,
    summary: p.summary ?? "",
    ...(p.tokens_after === undefined ? {} : { tokensAfter: p.tokens_after }),
    ...(failed ? { error: p.error } : {}),
  };
  const next = { ...state, live: replaceAt(state.live, index, done) };
  if (failed) return next;
  delete next.meter;
  if (state.activeTurnId === p.run_id) return next;
  return {
    ...next,
    sealedTurns: state.sealedTurns.includes(p.run_id)
      ? state.sealedTurns
      : [...state.sealedTurns, p.run_id],
    needsReplay: true,
  };
}

function applyDropped(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "bus.dropped");
  if (!p) return state;
  // Events were lost, so what is on screen may be incomplete: ask for a
  // replay from the last entry that is known to be whole.
  return { ...state, dropped: state.dropped + p.dropped, needsReplay: true };
}
