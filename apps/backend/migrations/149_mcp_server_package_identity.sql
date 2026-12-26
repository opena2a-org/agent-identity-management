-- Migration 149: the package a tool server is published as.
--
-- mcp_servers.package_ecosystem names the package index: 'npm', 'pypi', or
-- empty when none was given. mcp_servers.package_name is the package's name in
-- that index, at most 214 characters, or empty when none was given.
--
-- Both are written by POST /api/v1/mcp-servers and PUT /api/v1/mcp-servers/:id
-- from what the caller sends, and returned by the routes that read a tool
-- server. Nothing fills them in from the server's name or URL.
--
-- Rows written: none. Each existing row reads the default, empty, in both
-- columns.
--
-- Re-running this migration keeps both columns and every value in them.
--
-- Undone by a later migration that drops the two columns; the package
-- ecosystems and names stored in them are lost by that, and nothing else.

ALTER TABLE mcp_servers
    ADD COLUMN IF NOT EXISTS package_ecosystem VARCHAR(16) NOT NULL DEFAULT ''
        CONSTRAINT mcp_servers_package_ecosystem_check
        CHECK (package_ecosystem IN ('', 'npm', 'pypi'));

ALTER TABLE mcp_servers
    ADD COLUMN IF NOT EXISTS package_name VARCHAR(214) NOT NULL DEFAULT '';
