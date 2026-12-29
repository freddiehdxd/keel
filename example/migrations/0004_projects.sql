-- Workspace data belongs to the member, including its change history.
create table projects (
    id uuid primary key default gen_random_uuid(),
    owner_id bigint not null references keel.users(id) on delete cascade,
    name text not null check (length(name) between 1 and 100),
    status text not null check (status in ('planned', 'active', 'completed')),
    updated_at timestamptz not null default now()
);
create index projects_owner_idx on projects (owner_id, updated_at desc);

create table project_events (
    project_id uuid not null references projects(id) on delete cascade,
    action text not null check (action in ('created', 'updated')),
    occurred_at timestamptz not null default now()
);
create index project_events_project_idx on project_events (project_id, occurred_at desc);
