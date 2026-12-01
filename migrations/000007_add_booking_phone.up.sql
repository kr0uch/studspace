ALTER TABLE bookings
    ADD COLUMN phone VARCHAR(12) NOT NULL
        CHECK (phone ~ '^\+7[0-9]{10}$');
