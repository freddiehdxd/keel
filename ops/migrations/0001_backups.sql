-- Database backups Keel has taken, one row per attempt. Keel's tables live in
-- the schema "keel"; names are written out in full because connections use
-- search_path = public.

create table keel.backups (
	id          bigint generated always as identity primary key,
	-- Where the dump is in the backup bucket. Chosen by Keel.
	key         text        not null unique,
	-- The dump's length in bytes and its SHA-256 in hex, as written by
	-- pg_dump on this machine. A restore check compares the stored copy
	-- with both.
	size        bigint      not null default 0,
	sha256      text        not null default '',
	started_at  timestamptz not null,
	finished_at timestamptz,
	-- running: being made now.
	-- ok:      stored and its size confirmed.
	-- failed:  not usable; error says why.
	status      text        not null check (status in ('running', 'ok', 'failed')),
	-- Why the backup failed. Never holds a password or a connection string.
	error       text        not null default '',
	-- When a restore check last restored this backup and found it sound.
	checked_at  timestamptz
);

-- The newest good backup is looked up often: for alerts, for metrics and by
-- the restore check.
create index backups_status_finished_idx on keel.backups (status, finished_at desc);
