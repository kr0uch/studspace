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
WHERE status = $1::booking_status
  AND ($5::timestamptz IS NULL OR starts_at > $5)
  AND ($2::timestamptz IS NULL OR (created_at, booking_id) > ($2, $3))
ORDER BY created_at ASC, booking_id ASC
LIMIT $4;
