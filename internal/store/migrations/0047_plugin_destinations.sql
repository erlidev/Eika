-- The first-seen index holds URLs and email addresses beside hosts
-- (docs/design/sentry.md, section 3), and a content record keeps the id of
-- the untrusted wrapper it was in and the screen's score of its window (null
-- when the text was not scored).
ALTER TABLE destinations RENAME COLUMN host TO destination;
ALTER TABLE destinations
    ADD COLUMN content_id text NOT NULL DEFAULT '',
    ADD COLUMN score real;

-- Destinations a plugin tool may reach without asking: a send to them was
-- approved ("always for this destination"), or a `known` tool sent to one the
-- user named. approval_id is the approval that made it, '' for none.
CREATE TABLE plugin_destinations (
    server_id   text NOT NULL REFERENCES mcp_servers (id) ON DELETE CASCADE,
    tool        text NOT NULL,
    destination text NOT NULL,
    approval_id text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (server_id, tool, destination)
);

-- Grants: a tool's asks are answered while an argument has a value
-- ("always when calendar is work").
CREATE TABLE plugin_grants (
    server_id   text NOT NULL REFERENCES mcp_servers (id) ON DELETE CASCADE,
    tool        text NOT NULL,
    argument    text NOT NULL,
    value       text NOT NULL,
    approval_id text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (server_id, tool, argument, value)
);
