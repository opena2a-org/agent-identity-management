-- Migration 152: the package a tool server is published as.
--
-- mcp_servers.package_ecosystem is the ecosystem of the server's package:
-- 'npm', 'pypi', or the empty text for a server that names no package. The
-- list is closed, and the column's check holds it.
--
-- mcp_servers.package_name is the package's name in that ecosystem, or the
-- empty text. It holds at most 214 characters, the longest name npm accepts.
--
-- Both are what the caller stated when the server was registered or edited
-- (POST and PUT /api/v1/mcp-servers). Nothing fills them from the server's
-- name or URL, and nothing looks them up.
--
-- Rows written: none by a statement of this migration. Every existing row
-- reads the empty text in both columns, which is the columns' default.
--
-- Re-running this migration keeps both columns, their checks and every value
-- already stored.
--
-- Undone by a later migration that drops mcp_servers.package_ecosystem and
-- mcp_servers.package_name; the stated package of each server is lost by
-- that, and no other data.

ALTER TABLE mcp_servers
    ADD COLUMN IF NOT EXISTS package_ecosystem TEXT NOT NULL DEFAULT ''
        CONSTRAINT mcp_servers_package_ecosystem_check
        CHECK (package_ecosystem IN ('', 'npm', 'pypi'));

ALTER TABLE mcp_servers
    ADD COLUMN IF NOT EXISTS package_name TEXT NOT NULL DEFAULT ''
        CONSTRAINT mcp_servers_package_name_check
        CHECK (char_length(package_name) <= 214);
