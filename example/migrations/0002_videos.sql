-- Videos members upload. The file itself is in storage (keel.files); this
-- is the site's own record of it and of how processing went.
create table videos (
	id          bigint generated always as identity primary key,
	owner_id    bigint      not null,
	-- The stored file's public id.
	file_id     text        not null unique,
	title       text        not null,
	-- processing: the job has not finished. ready: can be played.
	-- failed: could not be processed; error says why, for the member.
	status      text        not null default 'processing' check (status in ('processing', 'ready', 'failed')),
	error       text        not null default '',
	duration_ms integer,
	width       integer,
	height      integer,
	created_at  timestamptz not null default now()
);
create index videos_owner_idx on videos (owner_id, created_at desc);
