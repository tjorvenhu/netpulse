-- Scope of an operator access token. 'read' (the default, and every token
-- created before this migration) only reads through the MCP endpoint.
-- 'write' adds a small, fixed set of MCP tools that change something
-- (docs/api/mcp.md, "Tools that change something"). The permissions those
-- tools need are held only where the role of the owner holds them as well.
ALTER TABLE operator_tokens ADD COLUMN scope text NOT NULL DEFAULT 'read' CHECK (scope IN ('read', 'write'));
