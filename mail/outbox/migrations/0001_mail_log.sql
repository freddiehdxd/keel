-- A record of every email the site sent or tried to send: who to, the
-- subject and how it went. Never the body, which can hold single-use links.

create table keel.mail_log (
	id         bigint generated always as identity primary key,
	to_addr    text        not null,
	subject    text        not null,
	-- queued: waiting to be sent. sent: handed to the mail server.
	-- failed: given up after the last attempt.
	status     text        not null default 'queued' check (status in ('queued', 'sent', 'failed')),
	attempts   integer     not null default 0,
	-- A short reason for the last failure, safe to show an operator.
	error      text        not null default '',
	created_at timestamptz not null,
	sent_at    timestamptz
);
create index mail_log_created_idx on keel.mail_log (created_at desc);
