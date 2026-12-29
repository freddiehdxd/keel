-- Settings an operator can change without a deploy: the site's name,
-- feature switches, maintenance mode. One row per setting that has been
-- changed from its default.

create table keel.settings (
	key        text primary key,
	value      text        not null,
	updated_at timestamptz not null,
	-- The account that last changed it; null when a command did.
	updated_by bigint
);
