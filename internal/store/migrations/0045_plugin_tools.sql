-- How the gate decides each plugin tool (docs/design/sentry.md, section 5):
-- allow, known, ask or block, and the argument that says where the tool
-- reaches. A row is proposed from the tool's annotations and schema when the
-- tool is first listed, and the user changes it on the Plugins page. The
-- hashes are of the description and the input schema as first listed, so a
-- later change is noticed. A tool with no row asks.
CREATE TABLE plugin_tools (
    server_id        text NOT NULL REFERENCES mcp_servers (id) ON DELETE CASCADE,
    tool             text NOT NULL,
    setting          text NOT NULL CHECK (setting IN ('allow', 'known', 'ask', 'block')),
    destination_arg  text NOT NULL DEFAULT '',
    read_only        boolean NOT NULL DEFAULT false,
    description_hash text NOT NULL DEFAULT '',
    schema_hash      text NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (server_id, tool)
);
