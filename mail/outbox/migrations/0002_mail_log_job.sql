-- The job that delivers each message, so the log can be put right when a
-- job ends without the delivery code having the last word: taken over after
-- a crash and given up, or removed by an operator.
alter table keel.mail_log add column job_id bigint;
