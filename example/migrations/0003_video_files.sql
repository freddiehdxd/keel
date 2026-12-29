-- Earlier versions could leave a video behind when an admin removed its
-- upload. Remove only rows whose stored file is already gone.
delete from videos v
where not exists (select 1 from keel.files f where f.public_id = v.file_id);

-- Storage removes objects before deleting the file row. Deleting that row
-- also removes the site's video, whichever screen initiated the deletion.
alter table videos add constraint videos_file_fk
    foreign key (file_id) references keel.files (public_id) on delete cascade;
