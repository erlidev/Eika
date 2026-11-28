/**
 * "Restore files" on a finished run's status strip: the run's project tree goes
 * back to how it was when the run started. The tree is checkpointed first and
 * the restore is committed, so a second restore of the same run undoes it.
 */

import { History } from "lucide-react";
import { useState } from "react";

import { ConfirmDialog } from "@/components/ConfirmDialog";
import { Button } from "@/components/ui/button";
import { useRestoreRun, useRunCheckpoints } from "@/features/session/queries";
import { failureText } from "@/lib/failure";

/** slowCheckpointMs is the time past which a checkpoint is reported (design/sentry.md, section 14). */
const slowCheckpointMs = 2000;

export function RestoreFiles({ runId }: { runId: string }) {
  const [asking, setAsking] = useState(false);
  const checkpoints = useRunCheckpoints(runId);
  const restore = useRestoreRun(runId);
  if (checkpoints.data?.restorable !== true) return null;
  const slow = checkpoints.data.checkpoints.find((c) => c.took_ms > slowCheckpointMs);
  return (
    <>
      <Button
        size="xs"
        variant="ghost"
        className="h-6 gap-1 px-1.5 text-xs"
        disabled={restore.isPending}
        title="Put the project's files back as they were before this run. The files as they are now are saved first, so this can be undone."
        onClick={() => {
          setAsking(true);
        }}
      >
        <History aria-hidden className="size-3" />
        Restore files
      </Button>
      {checkpoints.data.undoable && (
        <Button
          size="xs"
          variant="ghost"
          className="h-6 px-1.5 text-xs"
          disabled={restore.isPending}
          title="Put the files back as they were just before the last restore."
          onClick={() => {
            restore.mutate("undo");
          }}
        >
          Undo restore
        </Button>
      )}
      {slow !== undefined && (
        <span title="Checkpoints of a large tree slow a run down.">
          Checkpoint took {(slow.took_ms / 1000).toFixed(1)} s
        </span>
      )}
      {restore.isSuccess && (
        <span role="status">
          {restore.data.files === 0
            ? "Files already matched"
            : `Changed ${String(restore.data.files)} file${restore.data.files === 1 ? "" : "s"}`}
        </span>
      )}
      {restore.isError && (
        <span role="alert" className="text-destructive truncate">
          {failureText("restore the files", restore.error)}
        </span>
      )}
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        title="Restore files to before this run?"
        description="Files in this project that the run changed, deleted or added are put back as they were when it started. Files a checkpoint leaves out (over 10 MB, ignored by git, package directories) are not touched. The files as they are now are saved first, so the restore can be undone."
        confirmLabel="Restore"
        onConfirm={() => {
          restore.mutate("start");
        }}
      />
    </>
  );
}
