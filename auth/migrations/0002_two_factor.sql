-- Two-factor login: a code from an authenticator app as a second step.

-- One row per account that has started or finished setting it up.
create table keel.two_factor (
	user_id      bigint primary key references keel.users (id) on delete cascade,
	-- The shared secret, encrypted with AES-256-GCM under AUTH_SECRET_KEY. A
	-- copy of the database alone cannot produce codes.
	secret       bytea       not null,
	-- Null while the account is still setting it up: the secret has been
	-- shown but no code from it has been entered yet. Two-factor is on only
	-- once this is set.
	confirmed_at timestamptz,
	-- The 30-second step of the last code that was accepted. A code is
	-- accepted only for a later step, so each code works once.
	last_step    bigint      not null default 0,
	created_at   timestamptz not null default now()
);

-- Recovery codes: ten single-use codes for when the phone is lost. Only the
-- SHA-256 of a code is stored.
create table keel.recovery_codes (
	id         bigint generated always as identity primary key,
	user_id    bigint      not null references keel.users (id) on delete cascade,
	code_hash  bytea       not null,
	used_at    timestamptz,
	created_at timestamptz not null default now()
);
create index recovery_codes_user_id_idx on keel.recovery_codes (user_id);
