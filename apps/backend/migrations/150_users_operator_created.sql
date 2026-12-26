-- Migration 150: users.operator_created, the mark of an account the server's operator made.
--
-- The server's start seed (ADMIN_EMAIL and ADMIN_PASSWORD) and aim-bootstrap set it on the
-- administrator they create, and aim-bootstrap sets it on an account it writes again. Both
-- need access to the server or its database. No route of the API writes it: a registration
-- approval, a sign-in through a provider and a role change all leave it FALSE.
--
-- The platform administrator test reads it (UserRepository.GetSessionState): a request is a
-- platform administrator's when its user holds the admin role, the user's address is on
-- AIM_PLATFORM_ADMINS, and this column is TRUE. A role change to admin is refused for a user
-- whose address is on the list while this column is FALSE.
--
-- No row is marked here. The list is an environment variable, which a migration cannot read,
-- so the first start of the server after this migration marks, once, the active admins of the
-- admin.opena2a.org organization whose address is on the list at that start (cmd/server,
-- markListedSeedOrganizationAdmins). An account in another organization is marked by running
-- aim-bootstrap for it once.
--
-- Idempotent: ADD COLUMN IF NOT EXISTS. Every existing row reads FALSE.

ALTER TABLE users ADD COLUMN IF NOT EXISTS operator_created BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN users.operator_created IS
    'TRUE when the start seed or aim-bootstrap made the account; the platform administrator test requires it with the admin role and a listed address';
