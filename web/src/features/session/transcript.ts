/**
 * The transcript reducer. It folds the event stream (docs/api/events.md) into
 * the list of items the session view renders, and it is a pure function so
 * that a scripted event sequence is the whole test.
 *
 * Two sources feed one transcript. Stored pages are keyed by entry id. Run events
 * (`turn.start`, `message.delta`, `tool.*`) are the turn in flight and are
 * keyed by its `run_id`. A turn that ends is sealed: its live items are
 * dropped when catch-up delivers the stored entries, so
 * nothing is rendered twice.
 *
 * This file holds the state and its shapes. `liveEvents.ts` folds run events
 * into it and `entries.ts` folds stored entries into it.
 */

import type { CompactionReason, Timings, Usage } from "@/api/events";
import type { Entry, MessageImage, Question, Elicitation, QuestionNotice } from "@/api/types";

/** UserItem is a message the user sent. */
export type UserItem = {
  kind: "user";
  key: string;
  runId: string;
  entryId?: string;
  text: string;
  /** images are the pictures the message carries, as the model is sent them. */
  images: MessageImage[];
};

/** AssistantItem is model prose, accumulated from deltas while it streams. */
export type AssistantItem = {
  kind: "assistant";
  key: string;
  runId: string;
  entryId?: string;
  text: string;
  streaming: boolean;
  /**
   * timings is how fast the model call that wrote this message ran. It is
   * absent until the call reports its usage, which is when the endpoint
   * states its own speed and when the harness can state the rate it timed.
   */
  timings?: Timings;
};

/**
 * ReasoningItem is the model thinking: the reasoning it streamed before an
 * answer. It is its own row because it is not the answer, and the session
 * view shows it collapsed unless the reader asks for it.
 */
export type ReasoningItem = {
  kind: "reasoning";
  key: string;
  runId: string;
  entryId?: string;
  text: string;
  streaming: boolean;
};

/** ToolItem is one tool call with its streamed output and its result. */
export type ToolItem = {
  kind: "tool";
  key: string;
  runId: string;
  callId: string;
  name: string;
  arguments: unknown;
  /** output holds the chunks a running tool streamed, in arrival order. */
  output: string;
  /** content is what the model saw, present once the call finished. */
  content?: string;
  isError: boolean;
  details?: unknown;
  durationMs?: number;
  /** removed counts the windows ingest removed from the result, 0 when none. */
  removed: number;
  done: boolean;
};

/** ErrorItem is a run that failed. */
export type ErrorItem = {
  kind: "error";
  key: string;
  runId: string;
  message: string;
  retryable: boolean;
};

/** NoticeItem is a stored entry that is not part of the conversation. */
export type NoticeItem = {
  kind: "notice";
  key: string;
  runId: string;
  entryId?: string;
  text: string;
  entryKind: string;
  /** question is the structured question of a subagent's notice. */
  question?: QuestionNotice;
};

/**
 * CompactionItem is a compaction: the conversation above it was summarized,
 * and from here on the model reads the summary in its place. It stays on
 * screen as a divider, so the reader keeps the history the model no longer
 * sees.
 */
export type CompactionItem = {
  kind: "compaction";
  key: string;
  runId: string;
  entryId?: string;
  reason: CompactionReason;
  /** tokensBefore and tokensAfter are the context's estimated size. */
  tokensBefore: number;
  tokensAfter?: number;
  summary: string;
  boardAsOf?: string;
  /** running is whether the summary is still being written. */
  running: boolean;
  /** error says why a compaction failed, which leaves the conversation as it was. */
  error?: string;
};

/** TranscriptItem is one renderable row of the session view. */
export type TranscriptItem =
  UserItem | AssistantItem | ReasoningItem | ToolItem | ErrorItem | NoticeItem | CompactionItem;

/**
 * Meter is what the status bar states about the turn: how much of the model's
 * context window the conversation fills and what the turn has cost. Every
 * number in it was measured by the endpoint and reported in a turn.progress
 * or turn.end event, so nothing here is an estimate. It is absent until an
 * endpoint reports usage, because one that never does has nothing true to
 * show.
 */
export type Meter = {
  /** runId is the turn the measurements belong to. */
  runId: string;
  /** context is the last model call's prompt plus its response. */
  context: Usage;
  /** usage is what the turn has cost so far, over every model call. */
  usage: Usage;
  /** generationMs is the time the turn spent inside model responses. */
  generationMs: number;
  /** timings is how fast the last model call ran, absent until one is timed. */
  timings?: Timings;
  /** contextWindow belongs to the model that produced this measurement. */
  contextWindow: number;
  /** live is whether the turn this meter describes is still running. */
  live: boolean;
  /** source keeps a live measurement from being replaced by older replay entries. */
  source: "live" | "replay";
};

/** TranscriptState is everything the session view derives from the stream. */
export type TranscriptState = {
  /** sessionId is the session this transcript belongs to. */
  sessionId: string;
  /** committed holds the stored entries a replay delivered, in path order. */
  committed: TranscriptItem[];
  /** entries are the loaded stored entries in write order. */
  entries: Entry[];
  /** offPath holds known entries that the current head cannot reach. */
  offPath: ReadonlySet<string>;
  /** revision changes when a rewind invalidates in-flight page requests. */
  revision: number;
  /** entryIds are the entries already held, which is how a replay dedupes. */
  entryIds: ReadonlySet<string>;
  /** lastEntryId is the newest entry seen; a replay resumes after it. */
  lastEntryId: string;
  /** live holds the turn in flight, which no entry covers yet. */
  live: TranscriptItem[];
  /** sealedTurns are turns that ended and whose live items the next replay replaces. */
  sealedTurns: readonly string[];
  /** activeTurnId is the streaming turn's run_id, empty when nothing streams. */
  activeTurnId: string;
  /** meter is the measured cost and decode rate of the newest turn. */
  meter?: Meter;
  /** stopReason is why the last turn stopped. */
  stopReason?: string;
  /** questions are the `ask_user` calls waiting for an answer. */
  questions: Question[];
  /** elicitations are what MCP servers asked the user during tool calls, waiting for an answer. */
  elicitations: Elicitation[];
  /**
   * toolResults keeps every `tool.result` by call id. It serves two cases at
   * once: a result that arrives before its `tool.call` still reaches the card
   * the call creates, and a stored entry, which holds only the text the model
   * saw, gets back the exit code and the duration a replay would have lost.
   */
  toolResults: Record<string, ToolResultRecord>;
  /** needsReplay is set when the client must ask for a replay to catch up. */
  needsReplay: boolean;
  /** dropped counts the events the connection lost, for the status bar. */
  dropped: number;
};

/** ToolResultRecord is everything a `tool.result` said about one call. */
export type ToolResultRecord = {
  name: string;
  content: string;
  isError: boolean;
  details?: unknown;
  durationMs: number;
  removed: number;
};

/**
 * newTranscript returns the empty state for one session. Every field of
 * TranscriptState is named here, the optional `meter` and `stopReason`
 * included: the store resets by merging this over the session that was open,
 * so a field left out of it would survive the switch and go on describing a
 * session that is no longer on screen.
 */
export function newTranscript(sessionId: string): TranscriptState {
  return {
    sessionId,
    committed: [],
    entries: [],
    offPath: new Set(),
    revision: 0,
    entryIds: new Set(),
    lastEntryId: "",
    live: [],
    sealedTurns: [],
    activeTurnId: "",
    meter: undefined,
    stopReason: undefined,
    questions: [],
    elicitations: [],
    toolResults: {},
    needsReplay: false,
    dropped: 0,
  };
}

/**
 * cutOffText is what to tell the reader about a turn that stopped before the
 * model was finished, and nothing for one that stopped because it was. The
 * answer on screen is all there is, so the transcript has to say so: an
 * answer that simply stops reads as a bug in the harness.
 */
export function cutOffText(stopReason: string | undefined): string | undefined {
  switch (stopReason) {
    case "length":
      return "Cut off at the model's output limit. Ask it to continue, or raise Max output for this model.";
    case "content_filter":
      return "Cut off by the endpoint's content filter.";
    case "max_calls":
      return "Stopped at the limit of model calls for one run. Everything it did is kept: send a message to carry on.";
    case "max_wall_time":
      return "Stopped at the time limit for one run. Everything it did is kept: send a message to carry on.";
    default:
      return undefined;
  }
}

/** items is the whole transcript in render order. */
export function items(state: TranscriptState): TranscriptItem[] {
  return visibleItems(state.committed, state.live);
}

export function rowIdentity(item: TranscriptItem): string {
  return `${item.runId}:${item.kind}:${item.kind === "tool" ? item.callId : item.kind === "user" ? item.text : ""}`;
}

/** visibleItems keeps live turns in place of the stored rows they cover. */
export function visibleItems(
  committed: TranscriptItem[],
  live: TranscriptItem[],
): TranscriptItem[] {
  const failed = new Set(live.filter((item) => item.kind === "error").map((item) => item.runId));
  const liveRuns = new Set(
    live
      .filter((item) => item.kind !== "error" && !failed.has(item.runId))
      .map((item) => item.runId),
  );
  const failedRows = new Set(
    live.filter((item) => failed.has(item.runId) && item.kind !== "error").map(rowIdentity),
  );
  return [
    ...committed.filter(
      (item) =>
        item.runId === "" || (!liveRuns.has(item.runId) && !failedRows.has(rowIdentity(item))),
    ),
    ...live,
  ];
}

export function replaceAt(
  list: TranscriptItem[],
  index: number,
  item: TranscriptItem,
): TranscriptItem[] {
  const next = list.slice();
  next[index] = item;
  return next;
}

/** findTool locates the tool item of a call id in a list. */
export function findTool(list: TranscriptItem[], callId: string): number {
  return list.findIndex((item) => item.kind === "tool" && item.callId === callId);
}
