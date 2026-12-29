-- Personal access tokens: what a script or an app sends instead of a login.
-- Keel's tables live in the schema "keel"; names are written out in full
-- because connections use search_path = public.

create table keel.api_tokens (
	id           bigint generated always as identity primary key,
	-- The account the token acts for. Deleting the account deletes its
	-- tokens.
	user_id      bigint      not null references keel.users (id) on delete cascade,
	-- The owner's own name for the token, such as "Backup script".
	name         text        not null,
	-- The SHA-256 of the token. The token itself is shown once, when it is
	-- made, and is never stored.
	token_hash   bytea       not null unique,
	-- The first characters of the token, so its owner can tell their tokens
	-- apart in a list. Too few to help anyone guess the rest.
	prefix       text        not null,
	-- What the token may do, from the scopes the site offers.
	scopes       text[]      not null default '{}',
	-- When the token was last used, to the minute. Null until first use.
	last_used_at timestamptz,
	-- When the token stops working. Null means it does not expire.
	expires_at   timestamptz,
	created_at   timestamptz not null default now(),
	-- Set when the owner revokes the token. A revoked token never works
	-- again; its row is removed later by the cleanup pass.
	revoked_at   timestamptz
);
create index api_tokens_user_idx on keel.api_tokens (user_id, created_at desc);
