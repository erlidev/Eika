-- What the screen said of a plugin tool's description and schema when they
-- were first listed (docs/design/sentry.md, section 5, "Plugin descriptions"):
-- screen_hit marks a window at or over the threshold, and a null score is text
-- the guard did not score. description is the text the hashes record, so a
-- change can be shown beside it.
ALTER TABLE plugin_tools
    ADD COLUMN description  text NOT NULL DEFAULT '',
    ADD COLUMN screen_score real,
    ADD COLUMN screen_hit   boolean NOT NULL DEFAULT false;

-- A tool whose description or schema changed after it was first listed. The
-- tool keeps working; the Inbox shows the change until the user marks it seen,
-- which makes the new text the one the tool's hashes record. One open change
-- per tool and text.
CREATE TABLE plugin_tool_changes (
    id               text PRIMARY KEY,
    server_id        text NOT NULL REFERENCES mcp_servers (id) ON DELETE CASCADE,
    tool             text NOT NULL,
    old_description  text NOT NULL,
    description      text NOT NULL,
    schema           text NOT NULL,
    description_hash text NOT NULL,
    schema_hash      text NOT NULL,
    screen_score     real,
    screen_hit       boolean NOT NULL DEFAULT false,
    created_at       timestamptz NOT NULL DEFAULT now(),
    seen_at          timestamptz
);
CREATE UNIQUE INDEX plugin_tool_changes_open ON plugin_tool_changes (server_id, tool, description_hash, schema_hash)
    WHERE seen_at IS NULL;
