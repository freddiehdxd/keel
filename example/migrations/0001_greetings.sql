-- The example table behind the home page's htmx button.
create table greetings (
	id   bigint generated always as identity primary key,
	body text not null check (length(body) between 1 and 200)
);
