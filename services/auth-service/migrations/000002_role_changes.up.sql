-- Who changed which role. Users are not referenced, so that the record outlives
-- the account.
CREATE TABLE role_changes (
    id         uuid        PRIMARY KEY DEFAULT uuidv7(),
    user_id    uuid        NOT NULL,
    from_role  text        NOT NULL,
    to_role    text        NOT NULL,
    operator   text        NOT NULL CHECK (operator <> ''),
    changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX role_changes_user_id_idx ON role_changes (user_id);

-- The app role can add records, but not rewrite them.
REVOKE UPDATE, DELETE ON role_changes FROM auth_app;
