ALTER TABLE bookings
    ADD COLUMN student_group VARCHAR(100) NOT NULL
        CHECK (length(btrim(student_group)) > 0);
