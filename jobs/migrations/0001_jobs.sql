-- Background jobs. Keel's tables live in the schema "keel"; names are
-- written out in full because connections use search_path = public.

create table keel.jobs (
	id              bigint generated always as identity primary key,
	-- What the job does: the name its handler was registered under.
	kind            text        not null,
	-- Which pool of workers runs it.
	queue           text        not null default 'default',
	-- What the handler needs to know. Wiped when the job ends if the kind
	-- asks for that.
	payload         jsonb       not null default '{}',
	-- queued:  waiting for run_at.
	-- running: a worker has it.
	-- done:    finished; kept for a while for the record.
	-- failed:  given up after the last attempt; kept for review.
	status          text        not null default 'queued' check (status in ('queued', 'running', 'done', 'failed')),
	run_at          timestamptz not null default now(),
	attempts        integer     not null default 0,
	max_attempts    integer     not null,
	-- How long one attempt may take, and whether to wipe the payload at the
	-- end. Copied from the kind when the job is written, so a worker that
	-- finds another worker's dead job knows them too.
	timeout_seconds integer     not null,
	forget          boolean     not null default false,
	-- At most one waiting or running job may have a given key.
	unique_key      text,
	-- Which worker has the job, and when it is presumed dead.
	locked_by       text,
	deadline        timestamptz,
	-- Why the last attempt failed.
	last_error      text        not null default '',
	created_at      timestamptz not null default now(),
	started_at      timestamptz,
	finished_at     timestamptz
);

-- What a worker asks for: the next due job of a queue.
create index jobs_due_idx on keel.jobs (queue, run_at, id) where status = 'queued';
-- Jobs whose worker may have died.
create index jobs_running_idx on keel.jobs (deadline) where status = 'running';
-- Old finished jobs, for the cleanup.
create index jobs_finished_idx on keel.jobs (finished_at) where status in ('done', 'failed');
create unique index jobs_unique_key_idx on keel.jobs (unique_key) where status in ('queued', 'running');

-- Work that repeats. One row per schedule; the row lock makes sure one
-- process, not all of them, starts each run.
create table keel.job_schedules (
	name        text primary key,
	next_run_at timestamptz not null,
	last_run_at timestamptz
);
