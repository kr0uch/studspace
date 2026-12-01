SELECT
    booking_id,
    user_id,
    space_id,
    first_name,
    last_name,
    patronymic,
    occupation,
    student_group,
    phone,
    title,
    starts_at,
    ends_at,
    purpose,
    people_count,
    status,
    reject_reason_title,
    reject_reason_text,
    decided_by,
    decided_at,
    cancelled_by,
    cancelled_at,
    rescheduled_from_id,
    created_at,
    updated_at
FROM bookings
WHERE status IN ('approved', 'cancelled')
  AND ($1::timestamptz IS NULL OR (starts_at, booking_id) < ($1, $2))
ORDER BY starts_at DESC, booking_id DESC
LIMIT $3;
