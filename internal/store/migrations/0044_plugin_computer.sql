-- The plugin computer's id, recorded once per install. Stdio MCP servers run
-- there, one process per server shared by every session, so their environment
-- (which commonly holds tokens) is in no computer an agent can reach. Like the
-- memory and skills computers it has no computers row: the computers API, the
-- UI and the tools never see it.
CREATE TABLE plugin_computer (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    id        text NOT NULL CHECK (id <> '')
);
