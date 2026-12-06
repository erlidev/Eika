/** One plugin tool whose description or schema changed after it was first listed. */

import type { PluginChange } from "@/api/types";
import { ActionError, Notice } from "@/components/Notice";
import { OutputBlock } from "@/components/OutputBlock";
import { Button } from "@/components/ui/button";
import { useSeePluginChange } from "@/features/inbox/queries";
import { useMCPSelection } from "@/features/mcp";
import { useSettingsDialog } from "@/features/settings";
import { formatAgo } from "@/lib/format";

/** pretty indents a schema for reading; text that is not JSON is shown as sent. */
function pretty(schema: string): string {
  try {
    return JSON.stringify(JSON.parse(schema), null, 2);
  } catch {
    return schema;
  }
}

export type PluginChangeCardProps = { change: PluginChange };

export function PluginChangeCard({ change }: PluginChangeCardProps) {
  const see = useSeePluginChange();
  const select = useMCPSelection((s) => s.select);
  const showSettings = useSettingsDialog((s) => s.show);
  const title = `${change.plugin} changed ${change.tool}`;
  return (
    <article aria-label={title} className="bg-card space-y-3 rounded-md border p-3 sm:p-4">
      <header className="space-y-1">
        <h2 className="text-lg font-semibold break-words">{title}</h2>
        <p className="text-muted-foreground flex flex-wrap gap-x-1.5 text-xs">
          <span>{formatAgo(change.created_at)}</span>
          <button
            type="button"
            className="text-primary underline-offset-2 hover:underline"
            onClick={() => {
              select(change.server_id);
              showSettings("mcp");
            }}
          >
            Open the plugin
          </button>
        </p>
      </header>
      {change.screen_hit && (
        <Notice tone="warning">
          The screen flagged the new text: it may be written to steer the agent.
        </Notice>
      )}
      <section className="space-y-1">
        <h3 className="text-muted-foreground text-2xs font-semibold tracking-wide uppercase">
          Description before
        </h3>
        <p className="text-muted-foreground text-sm break-words whitespace-pre-wrap">
          {change.old_description || "(none)"}
        </p>
      </section>
      <section className="space-y-1">
        <h3 className="text-muted-foreground text-2xs font-semibold tracking-wide uppercase">
          Description now
        </h3>
        <p className="text-sm break-words whitespace-pre-wrap">{change.description || "(none)"}</p>
      </section>
      <OutputBlock label={`${change.tool} input schema now`} maxHeightClass="max-h-40">
        {pretty(change.schema)}
      </OutputBlock>
      <p className="text-muted-foreground text-xs">
        The tool keeps working with its setting. Change the setting on the plugin&apos;s page if
        this is not what you expect.
      </p>
      {see.isError && <ActionError action="mark this seen" error={see.error} />}
      <Button
        type="button"
        variant="outline"
        disabled={see.isPending}
        onClick={() => {
          see.mutate(change.id);
        }}
      >
        Seen
      </Button>
    </article>
  );
}
