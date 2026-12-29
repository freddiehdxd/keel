-- Accounts. Keel's tables live in the schema "keel"; names are written out in
-- full because connections use search_path = public.

create table keel.users (
	id               bigint generated always as identity primary key,
	-- The address as its owner typed it, and the lower-cased form that is
	-- compared and kept unique.
	email            text        not null,
	email_normalized text        not null unique,
	-- Null for an account that only logs in through Google.
	password_hash    text,
	google_sub       text unique,
	role             text        not null default 'user' check (role in ('user', 'admin')),
	suspended_at     timestamptz,
	last_login_at    timestamptz,
	-- Sessions whose last proof of identity is older than this are dead,
	-- whatever the session store says. Set when the password changes.
	sessions_valid_after timestamptz,
	created_at       timestamptz not null default now(),
	updated_at       timestamptz not null default now()
);

-- Single-use links: a pending sign-up, a password reset, an email change.
-- Only the SHA-256 of a token is stored. A pending sign-up holds an address
-- and nothing else: the password is chosen when the link is used.
create table keel.auth_tokens (
	id               bigint generated always as identity primary key,
	purpose          text        not null check (purpose in ('signup', 'reset', 'email_change')),
	token_hash       bytea       not null unique,
	-- Set for reset and email_change. A pending sign-up has no user yet.
	user_id          bigint references keel.users (id) on delete cascade,
	-- signup: the address being registered. email_change: the new address.
	email            text,
	email_normalized text,
	expires_at       timestamptz not null,
	used_at          timestamptz,
	created_at       timestamptz not null default now()
);
create index auth_tokens_expires_at_idx on keel.auth_tokens (expires_at);
create index auth_tokens_user_id_idx on keel.auth_tokens (user_id);

-- Browsers an account has logged in from, by the SHA-256 of a device cookie.
create table keel.devices (
	token_hash   bytea primary key,
	user_id      bigint      not null references keel.users (id) on delete cascade,
	created_at   timestamptz not null default now(),
	last_used_at timestamptz not null default now()
);
create index devices_user_id_idx on keel.devices (user_id);

-- The security event log. Rows outlive the account they are about.
create table keel.security_events (
	id         bigint generated always as identity primary key,
	user_id    bigint references keel.users (id) on delete set null,
	type       text        not null,
	ip         text        not null default '',
	user_agent text        not null default '',
	detail     jsonb       not null default '{}',
	created_at timestamptz not null default now()
);
create index security_events_user_idx on keel.security_events (user_id, created_at desc);
create index security_events_created_idx on keel.security_events (created_at desc);
