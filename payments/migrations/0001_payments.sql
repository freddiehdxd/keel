-- Payments: who pays through which provider, their subscriptions, every
-- payment, and what each account is entitled to. Keel's tables live in the
-- schema "keel"; names are written out in full because connections use
-- search_path = public.
--
-- There is deliberately no foreign key to keel.users: payments works without
-- auth's tables, and payment rows outlive the account they came from.

-- An account as a payment provider knows it.
create table keel.payment_customers (
	user_id              bigint      not null,
	provider             text        not null,
	-- The provider's id for the customer. Null for a provider that keeps no
	-- customer records.
	provider_customer_id text,
	-- The address receipts go to: the account's address when it last
	-- started a checkout or opened the billing portal.
	email                text        not null default '',
	created_at           timestamptz not null,
	updated_at           timestamptz not null,
	primary key (user_id, provider)
);
create unique index payment_customers_provider_idx on keel.payment_customers (provider, provider_customer_id)
	where provider_customer_id is not null;

-- A subscription, as last read from its provider.
create table keel.subscriptions (
	id                   bigint generated always as identity primary key,
	user_id              bigint      not null,
	provider             text        not null,
	provider_id          text        not null,
	-- The plan and price in the site's catalog.
	plan                 text        not null,
	price                text        not null,
	-- incomplete: the first payment has not been made.
	-- active:     paid and running.
	-- past_due:   a renewal payment failed and the provider is retrying.
	-- ended:      cancelled or given up on.
	status               text        not null check (status in ('incomplete', 'active', 'past_due', 'ended')),
	current_period_end   timestamptz,
	cancel_at_period_end boolean     not null default false,
	-- When the state above was read from the provider. An older reading
	-- never replaces a newer one.
	synced_at            timestamptz not null,
	created_at           timestamptz not null,
	updated_at           timestamptz not null,
	unique (provider, provider_id)
);
create index subscriptions_user_idx on keel.subscriptions (user_id);

-- One row per movement of money, including each renewal of a subscription.
-- This is the list of receipts and the source of the revenue figures.
create table keel.payments (
	id               bigint generated always as identity primary key,
	-- Null once the account has been deleted. The row stays for the books.
	user_id          bigint,
	provider         text        not null,
	provider_id      text        not null,
	-- Empty when the payment could not be matched to the catalog.
	plan             text        not null default '',
	price            text        not null default '',
	-- Whole minor units (cents) and an ISO currency code in lower case.
	amount           bigint      not null,
	currency         text        not null,
	status           text        not null check (status in ('pending', 'paid', 'failed', 'refunded', 'expired')),
	-- How much has been given back. A payment is "refunded" only when all
	-- of it has.
	refunded_amount  bigint      not null default 0,
	-- The provider's id of the subscription this payment renewed, if any.
	subscription_ref text,
	paid_at          timestamptz,
	refunded_at      timestamptz,
	created_at       timestamptz not null,
	updated_at       timestamptz not null,
	unique (provider, provider_id)
);
create index payments_user_idx on keel.payments (user_id, created_at desc, id desc);
create index payments_paid_idx on keel.payments (paid_at) where paid_at is not null;

-- What an account may use, and until when. This table is the single answer
-- to "may this account use X".
create table keel.entitlements (
	id         bigint generated always as identity primary key,
	user_id    bigint      not null,
	-- What is granted, such as "pro". Chosen by the site in its catalog.
	name       text        not null,
	-- Where it came from, and the id of that source: a subscription's or a
	-- payment's id at the provider, or a word for a grant made by hand.
	source     text        not null check (source in ('subscription', 'payment', 'grant')),
	source_ref text        not null,
	-- Null means it never ends.
	expires_at timestamptz,
	-- Which reminder about the coming end has been sent, if any.
	reminded   text        not null default '',
	created_at timestamptz not null,
	updated_at timestamptz not null,
	unique (user_id, name, source, source_ref)
);
create index entitlements_expiry_idx on keel.entitlements (expires_at) where expires_at is not null;

-- Every event a provider has sent that was applied. A second delivery of the
-- same event finds its row here and changes nothing.
create table keel.payment_events (
	provider    text        not null,
	event_id    text        not null,
	type        text        not null,
	received_at timestamptz not null,
	primary key (provider, event_id)
);
create index payment_events_received_idx on keel.payment_events (received_at);

-- Accounts that have been deleted. An event that arrives late for one is
-- ignored instead of bringing its rows back.
create table keel.payment_owners_gone (
	user_id bigint primary key,
	gone_at timestamptz not null default now()
);

-- The provider's ids of the customers of deleted accounts, and nothing else
-- about them. If a subscription starts for one after the deletion, from a
-- checkout that was left open, it is recognised here and cancelled.
create table keel.payment_customers_gone (
	provider             text        not null,
	provider_customer_id text        not null,
	gone_at              timestamptz not null default now(),
	primary key (provider, provider_customer_id)
);
