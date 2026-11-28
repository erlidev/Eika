/**
 * The strip under the composer: what the run is doing, which model it uses and
 * how hard it is thinking, how full its context window is, and the way to
 * abort. It sits below the box because the box is what the eye goes to, and a
 * status line is read after it, not through it.
 */

import { Brain, FoldVertical, Loader2, Radio, Search, Square, WifiOff } from "lucide-react";

import { useState } from "react";

import { ContextInspector, useRequestSelection } from "@/features/context";
import type { View } from "@/features/context";
import type { StreamStatus } from "@/api/stream";
import { useStreamStatus } from "@/api/useStream";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useSettingsDialog } from "@/features/settings";
import { ContextMeter } from "@/features/session/ContextMeter";
import { RestoreFiles } from "@/features/session/RestoreFiles";
import {
  useAbortRun,
  useCompact,
  useNextPrediction,
  useRunStatus,
} from "@/features/session/queries";
import { useSessionStore } from "@/features/session/store";
import {
  chatModels,
  useModel,
  useModels,
  useProviders,
  useUpdateModel,
} from "@/features/providers";
import { nextEffort } from "@/features/providers/efforts";
import type { Model } from "@/api/types";
import { failureText } from "@/lib/failure";
import { cn } from "@/lib/utils";

export type RunStatusBarProps = {
  sessionId: string;
  /**
   * agent says the session runs an agent, whose class picks the model and
   * whose model is chosen by its class: the model control would change
   * nothing, so it is not drawn.
   */
  agent: boolean;
  /** model is the model the composer will use. */
  model: string;
  /** onModelChange overrides the model for this session only. */
  onModelChange: (model: string) => void;
};

export function RunStatusBar({ sessionId, agent, model, onModelChange }: RunStatusBarProps) {
  const status = useRunStatus(sessionId);
  const abort = useAbortRun(sessionId);
  const compact = useCompact(sessionId);
  const hasHistory = useSessionStore((s) => s.committed.length > 0);
  const models = useModels();
  const providers = useProviders();
  const stream = useStreamStatus();
  const meter = useSessionStore((s) => s.meter);
  const prediction = useNextPrediction(sessionId, model);
  const dropped = useSessionStore((s) => s.dropped);
  const run = status.data?.run;
  const active = status.data?.active ?? false;
  const chosen = useModel(model);

  return (
    <div className="text-muted-foreground flex flex-wrap items-center gap-2 border-t px-3 py-1 text-xs">
      {active ? (
        <span className="text-foreground flex items-center gap-1.5 font-medium">
          <Loader2 aria-hidden className="size-3.5 animate-spin" />
          Running
        </span>
      ) : (
        <Badge variant="secondary" className="font-mono text-2xs">
          {run?.state ?? "idle"}
        </Badge>
      )}
      {run?.error !== undefined && run.error !== "" && (
        <span className="text-destructive truncate">{run.error}</span>
      )}

      {!agent && (
        <Select value={model} onValueChange={onModelChange}>
          <SelectTrigger size="sm" className="h-6 w-auto gap-1 text-xs" aria-label="Model">
            <SelectValue placeholder="model class" />
          </SelectTrigger>
          <SelectContent>
            {(providers.data?.providers ?? []).map((provider) => {
              const own = chatModels(models.data?.models).filter(
                (m) => m.provider_id === provider.id,
              );
              if (own.length === 0) return null;
              return (
                <SelectGroup key={provider.id}>
                  <SelectLabel className="text-xs">{provider.name}</SelectLabel>
                  {own.map((entry) => (
                    <SelectItem key={entry.id} value={entry.name} className="text-xs">
                      {entry.name}
                    </SelectItem>
                  ))}
                </SelectGroup>
              );
            })}
          </SelectContent>
        </Select>
      )}

      {chosen && !agent && <EffortCycle model={chosen} />}

      <ContextMeter meter={meter} prediction={prediction.data} />
      <InspectContext sessionId={sessionId} model={agent ? "" : model} />
      {!active && hasHistory && (
        <Button
          size="xs"
          variant="ghost"
          className="h-6 gap-1 px-1.5 text-xs"
          disabled={compact.isPending}
          title="Summarize the older part of the conversation now, keeping the newest messages. Type /compact and a focus in the message box to say what the summary should keep."
          onClick={() => {
            compact.mutate(model === "" ? {} : { model });
          }}
        >
          <FoldVertical aria-hidden className="size-3" />
          Compact
        </Button>
      )}
      {!active && run !== undefined && <RestoreFiles runId={run.id} />}
      {compact.isError && (
        <span role="alert" className="text-destructive truncate">
          {failureText("compact the conversation", compact.error)}
        </span>
      )}

      <span className="ml-auto flex items-center gap-2">
        {dropped > 0 && <span title="Events the connection lost">{dropped} dropped</span>}
        <LiveUpdates status={stream} />
        {active && run && (
          <Button
            size="xs"
            variant="destructive"
            disabled={abort.isPending}
            onClick={() => {
              abort.mutate(run.id);
            }}
          >
            <Square aria-hidden className="size-3" />
            Abort
          </Button>
        )}
      </span>
    </div>
  );
}

function InspectContext({ sessionId, model }: { sessionId: string; model: string }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button
        size="xs"
        variant="ghost"
        onClick={() => {
          setOpen(true);
        }}
        aria-label="Inspect context"
      >
        <Search aria-hidden />
        Inspect
      </Button>
      {open && (
        <OpenInspector
          sessionId={sessionId}
          model={model}
          onClose={() => {
            setOpen(false);
          }}
        />
      )}
    </>
  );
}

function OpenInspector({
  sessionId,
  model,
  onClose,
}: {
  sessionId: string;
  model: string;
  onClose: () => void;
}) {
  const requests = useRequestSelection(sessionId, model);
  const showSettings = useSettingsDialog((s) => s.show);
  const [view, setView] = useState<View>("system");
  return (
    <ContextInspector
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      view={view}
      onView={setView}
      requests={requests}
      onSettings={(tab) => {
        onClose();
        showSettings(tab);
      }}
    />
  );
}

/** liveText is what each state of the event stream means for the page. */
const liveText: Record<StreamStatus, { label: string; title: string }> = {
  open: { label: "Live", title: "Live updates on" },
  connecting: { label: "Connecting…", title: "Connecting for live updates" },
  reconnecting: { label: "Reconnecting…", title: "Live connection dropped, retrying" },
  idle: { label: "Not live", title: "No live connection: showing the last load" },
};

type LiveUpdatesProps = { status: StreamStatus };

/**
 * LiveUpdates shows whether the event stream is connected, which is what
 * keeps a run's output and the rest of the page current.
 */
function LiveUpdates({ status }: LiveUpdatesProps) {
  const { label, title } = liveText[status];
  const Icon = status === "open" ? Radio : status === "idle" ? WifiOff : Loader2;
  return (
    <span
      role="status"
      title={title}
      aria-label={`Live updates: ${label}`}
      className={cn(
        "flex items-center gap-1",
        status === "open" && "text-success",
        status === "reconnecting" && "text-warning",
      )}
    >
      <Icon
        aria-hidden
        className={cn(
          "size-3.5",
          (status === "connecting" || status === "reconnecting") && "animate-spin",
        )}
      />
      {label}
    </span>
  );
}

type EffortCycleProps = { model: Model };

/**
 * EffortCycle is how hard the model thinks, and the way to change it without
 * leaving the session: one click moves to the next word in the model's own
 * list. The list is the model's setting, so the change applies to the next
 * run in any session that uses it.
 */
function EffortCycle({ model }: EffortCycleProps) {
  const update = useUpdateModel();
  const efforts = model.reasoning_efforts;
  if (efforts.length === 0) return null;
  const current = model.reasoning_effort ?? "";
  const next = nextEffort(current, efforts);

  return (
    <button
      type="button"
      disabled={update.isPending}
      title={`Reasoning effort: ${current === "" ? "default" : current}. Click for ${next}.`}
      className={cn(
        "hover:bg-accent flex h-6 items-center gap-1 rounded-md border px-1.5 transition-colors",
        "focus-visible:ring-ring focus-visible:ring-1 focus-visible:outline-none",
        "disabled:opacity-50",
      )}
      onClick={() => {
        update.mutate({ id: model.id, input: { reasoning_effort: next } });
      }}
    >
      <Brain aria-hidden className="size-3" />
      <span className="sr-only">Reasoning effort, click to cycle: </span>
      <span className="font-mono">{current === "" ? "default" : current}</span>
    </button>
  );
}
