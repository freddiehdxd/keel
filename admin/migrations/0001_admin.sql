-- The admin panel's own tables.

-- Who did what in the admin panel, and how it went. Rows are written by the
-- panel itself for every request that changes something, and are never
-- changed or removed by it. There is deliberately no foreign key to
-- keel.users: the record outlives the account.
create table keel.admin_audit (
	id          bigint generated always as identity primary key,
	actor_id    bigint,
	actor_email text        not null,
	-- The part of the panel: "users", "jobs", a site's own section.
	section     text        not null,
	-- What was done: "update", "action:suspend", "export".
	action      text        not null,
	-- What it was done to: a row's id, or "" for the whole section.
	target      text        not null default '',
	detail      jsonb       not null default '{}',
	ip          text        not null default '',
	ok          boolean     not null,
	error       text        not null default '',
	created_at  timestamptz not null
);
create index admin_audit_created_idx on keel.admin_audit (created_at desc);
create index admin_audit_actor_idx on keel.admin_audit (actor_id, created_at desc);
create index admin_audit_target_idx on keel.admin_audit (section, target);

-- What a reviewer decided about an uploaded file. A file with no row here
-- has not been looked at. The key is the file's public id; there is no
-- foreign key so that the panel works on a site without the storage tables.
create table keel.upload_reviews (
	file_id     text primary key,
	status      text        not null check (status in ('approved', 'removed')),
	reviewed_by bigint,
	reviewed_at timestamptz not null
);
