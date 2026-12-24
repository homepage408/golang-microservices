CREATE TABLE user_profiles (
    user_id    uuid        PRIMARY KEY,
    email      text        NOT NULL,
    full_name  text        NOT NULL CHECK (char_length(full_name) BETWEEN 1 AND 100),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
