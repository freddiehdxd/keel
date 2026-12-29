-- Files visitors upload, and uploads still on their way. Keel's tables live
-- in the schema "keel"; names are written out in full because connections
-- use search_path = public.

create table keel.files (
	id               bigint generated always as identity primary key,
	-- The id used in URLs and by the browser: random, so it says nothing
	-- about how many files exist and cannot be guessed.
	public_id        text        not null unique,
	-- The account the file belongs to. There is deliberately no foreign key
	-- to keel.users: storage works without auth's tables, and a file's
	-- objects must be deleted from storage by code, not by a cascade.
	owner_id         bigint      not null,
	kind             text        not null,
	-- pending:  the browser is still sending parts.
	-- checking: the server is checking what arrived.
	-- ready:    checked and usable.
	-- refused:  failed a check; kept briefly so the browser can be told why.
	-- deleting: to be removed from storage, then from this table.
	status           text        not null check (status in ('pending', 'checking', 'ready', 'refused', 'deleting')),
	-- Where the object is in storage. Chosen by the server, never by the
	-- visitor.
	object_key       text        not null unique,
	-- The visitor's name for the file, cleaned. Only ever shown and used as
	-- the file name of a download.
	name             text        not null,
	-- The type worked out from the file's own first bytes.
	content_type     text        not null,
	size             bigint      not null,
	part_size        bigint      not null,
	-- The storage service's id for the unfinished upload; null once joined.
	upload_id        text,
	-- Identifies the same file being started again, so it can be resumed.
	resume_hash      text        not null,
	-- True once the original has been moved to the public bucket.
	published        boolean     not null default false,
	-- False when only the resized variants were kept.
	original_kept    boolean     not null default true,
	width            integer,
	height           integer,
	-- Why it was refused: a short code.
	refusal          text,
	check_started_at timestamptz,
	-- When an unfinished or refused upload is removed.
	expires_at       timestamptz,
	created_at       timestamptz not null,
	completed_at     timestamptz
);
-- One unfinished upload per account, kind and file.
create unique index files_resume_idx on keel.files (owner_id, kind, resume_hash) where status = 'pending';
create index files_owner_idx on keel.files (owner_id, kind, created_at desc);
create index files_cleanup_idx on keel.files (status, expires_at) where status <> 'ready';

-- Resized copies of a picture.
create table keel.file_variants (
	file_id      bigint  not null references keel.files (id) on delete cascade,
	name         text    not null,
	object_key   text    not null,
	-- True when the variant is in the public bucket.
	public       boolean not null,
	content_type text    not null,
	width        integer not null,
	height       integer not null,
	size         bigint  not null,
	primary key (file_id, name)
);

-- Accounts that have been deleted. An upload cannot be started for one, so
-- an upload beginning at the very moment its account is deleted is refused
-- instead of being left behind with no owner.
create table keel.file_owners_gone (
	owner_id bigint primary key,
	gone_at  timestamptz not null default now()
);
