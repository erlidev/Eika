/**
 * The stored half of the transcript reducer: it turns the entries a page or a
 * replay delivers into `TranscriptState.committed`, and folds a stored
 * `session.message` event in. Live turns are in `liveEvents.ts`; the state
 * both fold into is in `transcript.ts`.
 */

import { payloadOf } from "@/api/events";
import type { EikaEvent, SessionMessage } from "@/api/events";
import type { Compaction, Entry, Message, QuestionNotice, SessionOutline } from "@/api/types";
import { findTool, replaceAt, rowIdentity } from "@/features/session/transcript";
import type { Meter, TranscriptItem, TranscriptState } from "@/features/session/transcript";

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

/** asMessage narrows a stored entry payload to a provider message. */
function asMessage(payload: unknown): Message | null {
  if (!isRecord(payload)) return null;
  const role = payload.role;
  if (typeof role !== "string") return null;
  return payload as Message;
}

/** asCompaction narrows a stored compaction entry's payload. */
function asCompaction(payload: unknown): Compaction | null {
  if (!isRecord(payload) || typeof payload.summary !== "string") return null;
  return payload as Compaction;
}

/** entryItems turns one stored entry into the items it renders as. */
function entryItems(p: SessionMessage): TranscriptItem[] {
  const message = asMessage(p.message);
  switch (p.kind) {
    case "user":
      // A background turn's message carries only the context block the model
      // reads, with the notices it delivers; there is nothing the user wrote.
      if ((message?.content ?? "") === "" && (message?.images ?? []).length === 0) return [];
      return [
        {
          kind: "user",
          key: p.entry_id,
          runId: p.run_id ?? "",
          entryId: p.entry_id,
          text: message?.content ?? "",
          images: message?.images ?? [],
        },
      ];
    case "assistant": {
      const out: TranscriptItem[] = [];
      if (message?.reasoning) {
        out.push({
          kind: "reasoning",
          key: `${p.entry_id}:reasoning`,
          runId: p.run_id ?? "",
          entryId: p.entry_id,
          text: message.reasoning,
          streaming: false,
        });
      }
      if (message?.content) {
        out.push({
          kind: "assistant",
          key: p.entry_id,
          runId: p.run_id ?? "",
          entryId: p.entry_id,
          text: message.content,
          streaming: false,
          ...(message.metrics?.timings === undefined ? {} : { timings: message.metrics.timings }),
        });
      }
      for (const call of message?.tool_calls ?? []) {
        out.push({
          kind: "tool",
          key: call.id,
          runId: p.run_id ?? "",
          callId: call.id,
          name: call.name,
          arguments: call.arguments,
          output: "",
          isError: false,
          removed: 0,
          done: false,
        });
      }
      return out;
    }
    case "compaction": {
      const c = asCompaction(p.message);
      return [
        {
          kind: "compaction",
          key: p.entry_id,
          runId: p.run_id ?? "",
          entryId: p.entry_id,
          reason: c?.reason ?? "manual",
          tokensBefore: c?.tokens_before ?? 0,
          ...(c === null ? {} : { tokensAfter: c.tokens_after }),
          summary: c?.summary ?? "",
          ...(c?.board_as_of === undefined ? {} : { boardAsOf: c.board_as_of }),
          running: false,
        },
      ];
    }
    default:
      return [
        {
          kind: "notice",
          key: p.entry_id,
          runId: p.run_id ?? "",
          entryId: p.entry_id,
          text:
            message?.content ??
            (isRecord(p.message) && typeof p.message.text === "string" ? p.message.text : ""),
          entryKind: p.kind,
          ...(isRecord(p.message) && isRecord(p.message.question)
            ? { question: p.message.question as QuestionNotice }
            : {}),
        },
      ];
  }
}

/** mergeEntries combines pages and catch-up responses by entry ID. */
export function mergeEntries(current: Entry[], incoming: Entry[]): Entry[] {
  const entries = new Map(current.map((entry) => [entry.id, entry]));
  for (const entry of incoming) entries.set(entry.id, entry);
  return [...entries.values()].sort((a, b) => a.seq - b.seq);
}

/** applyOutline selects the current branch while keeping pages in write order. */
export function applyOutline(state: TranscriptState, outline: SessionOutline): TranscriptState {
  const nodes = new Map(outline.nodes.map((node) => [node.id, node]));
  const path = new Set<string>();
  let id = outline.head_entry_id;
  while (id !== undefined && !path.has(id)) {
    path.add(id);
    id = nodes.get(id)?.parent_id;
  }
  const offPath = new Set(
    outline.nodes.filter((node) => !path.has(node.id)).map((node) => node.id),
  );
  return applyEntries(
    { ...state, offPath, meter: state.meter?.source === "replay" ? undefined : state.meter },
    [],
  );
}

// Stored entries are immutable. Keep their rows stable across page loads so
// memoised transcript items do not render again when only older entries arrive.
const entryRows = new WeakMap<Entry, TranscriptItem[]>();

/** applyEntries builds rows and the tool-call index in one pass. */
export function applyEntries(
  state: TranscriptState,
  incoming: Entry[],
  completed: readonly string[] = [],
): TranscriptState {
  const entries = mergeEntries(state.entries, incoming);
  const committed: TranscriptItem[] = [];
  const entryIds = new Set<string>();
  const tools = new Map<string, number>();
  const completedIds = new Set(completed);
  const failed = new Set(
    state.live.filter((item) => item.kind === "error").map((item) => item.runId),
  );
  const storedKinds = new Set<string>();
  let meter = state.meter;
  for (const entry of entries) {
    entryIds.add(entry.id);
    if (state.offPath.has(entry.id)) continue;
    const payload: SessionMessage = {
      session_id: state.sessionId,
      entry_id: entry.id,
      kind: entry.kind,
      created_at: entry.created_at,
      ...(entry.run_id === undefined ? {} : { run_id: entry.run_id }),
      message:
        entry.kind === "compaction"
          ? entry.compaction
          : entry.text !== undefined
            ? {
                role: "system",
                content: entry.text,
                ...(entry.question === undefined ? {} : { question: entry.question }),
              }
            : entry.message,
    };
    const message = asMessage(payload.message);
    const metrics = message?.metrics;
    if (
      metrics !== undefined &&
      (state.activeTurnId === "" || state.activeTurnId === metrics.run_id) &&
      !(meter?.source === "live" && meter.runId !== metrics.run_id)
    ) {
      meter = {
        runId: metrics.run_id,
        usage: metrics.usage,
        context: metrics.context,
        generationMs: metrics.generation_ms,
        contextWindow: metrics.context_window,
        live: false,
        source: "replay",
        ...(metrics.timings === undefined ? {} : { timings: metrics.timings }),
      };
    }
    if (entry.kind === "compaction" && meter?.source === "replay") meter = undefined;
    if (entry.kind === "tool_result") {
      const callId = message?.tool_call_id ?? "";
      const index = tools.get(callId);
      const item = index === undefined ? undefined : committed[index];
      if (index !== undefined && item?.kind === "tool") {
        const known = state.toolResults[callId];
        committed[index] = {
          ...item,
          content: message?.content ?? "",
          isError: message?.is_error ?? false,
          removed: message?.removed ?? 0,
          done: true,
          ...(known === undefined ? {} : { details: known.details, durationMs: known.durationMs }),
        };
      }
      continue;
    }
    let rows = entryRows.get(entry);
    if (rows === undefined) {
      rows = entryItems(payload);
      entryRows.set(entry, rows);
    }
    for (const item of rows) {
      if (item.kind === "tool") tools.set(item.callId, committed.length);
      if (item.runId !== "") storedKinds.add(rowIdentity(item));
      committed.push(item);
    }
  }
  const live = state.live.filter((item) => {
    if (!completedIds.has(item.runId) || item.kind === "error") return true;
    if (!failed.has(item.runId)) return false;
    return !storedKinds.has(rowIdentity(item));
  });
  return {
    ...state,
    entries,
    committed,
    live,
    meter,
    activeTurnId: completedIds.has(state.activeTurnId) ? "" : state.activeTurnId,
    sealedTurns: state.sealedTurns.filter((id) => !completedIds.has(id)),
    entryIds,
    lastEntryId: entries.at(-1)?.id ?? "",
  };
}

export function applySessionMessage(state: TranscriptState, e: EikaEvent): TranscriptState {
  const p = payloadOf(e, "session.message");
  if (p?.session_id !== state.sessionId) return state;
  // Replay runs alongside the live stream, so the same entry can arrive
  // twice. An entry already held is a no-op.
  if (state.entryIds.has(p.entry_id)) return state;

  // The sealed turns' entries are what is arriving, so their live items go.
  const live =
    state.sealedTurns.length === 0
      ? state.live
      : state.live.filter((item) => !state.sealedTurns.includes(item.runId));
  const sealedTurns = state.sealedTurns.length === 0 ? state.sealedTurns : [];

  const message = asMessage(p.message);
  const metrics = message?.metrics;
  const mayRestoreMetrics =
    metrics !== undefined &&
    (state.activeTurnId === "" || state.activeTurnId === metrics.run_id) &&
    !(state.meter?.source === "live" && state.meter.runId !== metrics.run_id);
  const storedMeter: Meter | undefined = mayRestoreMetrics
    ? {
        runId: metrics.run_id,
        usage: metrics.usage,
        context: metrics.context,
        generationMs: metrics.generation_ms,
        contextWindow: metrics.context_window,
        live: false,
        source: "replay",
        ...(metrics.timings === undefined ? {} : { timings: metrics.timings }),
      }
    : undefined;

  const base = {
    ...state,
    live,
    sealedTurns,
    entryIds: new Set(state.entryIds).add(p.entry_id),
    lastEntryId: p.entry_id,
    needsReplay: false,
    ...(storedMeter === undefined ? {} : { meter: storedMeter }),
  };
  // A measurement replayed from before a compaction is of a context the next
  // request no longer sends.
  if (p.kind === "compaction" && base.meter?.source === "replay") delete base.meter;

  // A tool result completes the call its assistant entry already introduced
  // rather than adding a row of its own.
  if (p.kind === "tool_result") {
    const callId = message?.tool_call_id ?? "";
    const index = findTool(base.committed, callId);
    const item = base.committed[index];
    if (index >= 0 && item?.kind === "tool") {
      const known = base.toolResults[callId];
      return {
        ...base,
        committed: replaceAt(base.committed, index, {
          ...item,
          content: message?.content ?? "",
          isError: message?.is_error ?? false,
          removed: message?.removed ?? 0,
          done: true,
          ...(known === undefined ? {} : { details: known.details, durationMs: known.durationMs }),
        }),
      };
    }
    // The call may be on an older page. Keep the result hidden until it loads.
    return base;
  }
  return { ...base, committed: [...base.committed, ...entryItems(p)] };
}
