-- A restore takes a checkpoint of the tree before it changes anything, and
-- commits the restore itself, so both are rows a later restore can name.
ALTER TABLE checkpoints DROP CONSTRAINT checkpoints_label_check;
ALTER TABLE checkpoints ADD CONSTRAINT checkpoints_label_check
    CHECK (label IN ('start', 'end', 'before-restore', 'restore'));
