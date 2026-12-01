package service

import (
	"context"
	stderrors "errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kr0uch/studspace/internal/core/models/dto"
	"github.com/kr0uch/studspace/internal/core/models/entities"
	"github.com/kr0uch/studspace/pkg/errors"
	"github.com/kr0uch/studspace/pkg/utils"
)

const maxPendingBookings = 3

type BookingRepository interface {
	CreateBooking(ctx context.Context, booking entities.Booking) (*entities.Booking, error)
	GetBookingByID(ctx context.Context, bookingID int64) (*entities.Booking, error)
	ListUserBookings(ctx context.Context, userID int64, tab entities.UserBookingTab, now time.Time, cursorAt *time.Time, cursorID int64, limit int) ([]entities.Booking, error)
	ListAdminBookings(ctx context.Context, tab entities.AdminBookingTab, now time.Time, cursorAt *time.Time, cursorID int64, limit int) ([]entities.Booking, error)
	CountPendingBookingsByUser(ctx context.Context, userID int64, now time.Time) (int, error)
	HasPendingReschedule(ctx context.Context, bookingID int64) (bool, error)
	CountBookingsByStatus(ctx context.Context, status entities.BookingStatus, now time.Time) (int, error)
	ListOverlappingBookings(ctx context.Context, spaceID int16, startsAt, endsAt time.Time, excludeBookingID *int64) ([]entities.Booking, error)
	ListBookingsInRange(ctx context.Context, from, to time.Time, spaceID *int16) ([]entities.Booking, error)
	ListBusyBookingDays(ctx context.Context, from, to time.Time) ([]time.Time, error)
	ApproveBooking(ctx context.Context, bookingID, actorUserID int64, now time.Time) (*entities.Booking, error)
	RejectBooking(ctx context.Context, bookingID, actorUserID int64, now time.Time, reason entities.RejectReason) (*entities.Booking, error)
	WithdrawBooking(ctx context.Context, bookingID, actorUserID int64, now time.Time) (*entities.Booking, error)
	CancelBooking(ctx context.Context, bookingID, actorUserID int64, now time.Time, actor entities.CancelActor) (*entities.Booking, error)
	ReturnBookingToReview(ctx context.Context, bookingID, actorUserID int64, now time.Time) (*entities.Booking, error)
	RescheduleBooking(ctx context.Context, bookingID, actorUserID int64, now time.Time, spaceID int16, startsAt, endsAt time.Time) (*entities.Booking, error)
}

type BookingService struct {
	bookings BookingRepository
	spaces   SpaceRepository
	users    UserRepository
	notify   NotifyRepository
}

func NewBookingService(
	bookings BookingRepository,
	spaces SpaceRepository,
	users UserRepository,
	notify NotifyRepository,
) *BookingService {
	return &BookingService{
		bookings: bookings,
		spaces:   spaces,
		users:    users,
		notify:   notify,
	}
}

func (s *BookingService) CreateBooking(ctx context.Context, actor entities.User, in dto.CreateBooking, now time.Time) (*entities.Booking, error) {
	firstName, lastName := actor.FirstName, actor.LastName
	fields := map[string]string{}
	for _, field := range []struct {
		name  string
		value *string
		out   *string
	}{
		{"first_name", in.FirstName, &firstName},
		{"last_name", in.LastName, &lastName},
	} {
		if field.value == nil {
			continue
		}
		*field.out = strings.TrimSpace(*field.value)
		if *field.out == "" {
			fields[field.name] = "обязательное поле"
		} else if utf8.RuneCountInString(*field.out) > maxUserNameLen {
			fields[field.name] = "не больше 100 символов"
		}
	}
	in.StudentGroup = strings.TrimSpace(in.StudentGroup)
	if n := utf8.RuneCountInString(in.StudentGroup); n < 1 || n > 100 {
		fields["student_group"] = "от 1 до 100 символов"
	}
	phone, validPhone := normalizeBookingPhone(in.Phone)
	if !validPhone {
		fields["phone"] = "укажите номер: +7 или 8 и 10 цифр"
	}
	if len(fields) > 0 {
		return nil, errors.Validation(fields)
	}

	space, err := activeSpace(ctx, s.spaces, in.SpaceID)
	if err != nil {
		return nil, err
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Purpose = strings.TrimSpace(in.Purpose)
	if err := s.validateBookingInput(*space, in.StartsAt, in.EndsAt, in.Title, in.Purpose, in.PeopleCount, now); err != nil {
		return nil, err
	}

	pending, err := s.bookings.CountPendingBookingsByUser(ctx, actor.UserID, now)
	if err != nil {
		return nil, err
	}
	if pending >= maxPendingBookings {
		return nil, errors.ErrTooManyPending
	}

	overlaps, err := loadSlotOverlaps(ctx, s.bookings, in.SpaceID, in.StartsAt, in.EndsAt, nil)
	if err != nil {
		return nil, err
	}
	if overlaps.HardConflict() {
		return nil, errors.ErrSlotConflict
	}

	return s.bookings.CreateBooking(ctx, entities.Booking{
		UserID:       actor.UserID,
		SpaceID:      in.SpaceID,
		FirstName:    firstName,
		LastName:     lastName,
		Patronymic:   actor.Patronymic,
		Occupation:   actor.Occupation,
		StudentGroup: in.StudentGroup,
		Phone:        phone,
		Title:        in.Title,
		StartsAt:     in.StartsAt,
		EndsAt:       in.EndsAt,
		Purpose:      in.Purpose,
		PeopleCount:  in.PeopleCount,
	})
}

func (s *BookingService) GetBookingByID(ctx context.Context, actor entities.User, bookingID int64) (*entities.Booking, error) {
	booking, err := s.bookings.GetBookingByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if booking.UserID != actor.UserID && !actor.IsAdmin() {
		return nil, errors.ErrForbidden
	}
	return booking, nil
}

func (s *BookingService) ListUserBookings(ctx context.Context, actor entities.User, in dto.ListUserBookings) ([]entities.Booking, *string, error) {
	if actor.UserID != in.UserID && !actor.IsAdmin() {
		return nil, nil, errors.ErrForbidden
	}
	switch in.Tab {
	case entities.UserBookingTabActive, entities.UserBookingTabHistory:
	default:
		return nil, nil, errors.Validation(map[string]string{"tab": "неизвестная вкладка"})
	}
	cursorAt, cursorID, limit, err := listCursor(in.Cursor, in.Limit)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.bookings.ListUserBookings(ctx, in.UserID, in.Tab, in.Now, cursorAt, cursorID, fetchLimit(limit))
	if err != nil {
		return nil, nil, err
	}
	return clipBookingPage(rows, limit, func(booking entities.Booking) (time.Time, int64) {
		return booking.StartsAt, booking.BookingID
	})
}

func (s *BookingService) ListAdminBookings(ctx context.Context, actor entities.User, in dto.ListAdminBookings) ([]entities.Booking, *string, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, nil, err
	}
	switch in.Tab {
	case entities.AdminBookingTabNew, entities.AdminBookingTabApproved, entities.AdminBookingTabRejected:
	default:
		return nil, nil, errors.Validation(map[string]string{"tab": "неизвестная вкладка"})
	}
	cursorAt, cursorID, limit, err := listCursor(in.Cursor, in.Limit)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.bookings.ListAdminBookings(ctx, in.Tab, in.Now, cursorAt, cursorID, fetchLimit(limit))
	if err != nil {
		return nil, nil, err
	}
	key := func(booking entities.Booking) (time.Time, int64) {
		return booking.CreatedAt, booking.BookingID
	}
	if in.Tab == entities.AdminBookingTabApproved {
		key = func(booking entities.Booking) (time.Time, int64) {
			return booking.StartsAt, booking.BookingID
		}
	}
	return clipBookingPage(rows, limit, key)
}

func (s *BookingService) CountBookingsByStatus(ctx context.Context, actor entities.User, status entities.BookingStatus, now time.Time) (int, error) {
	if err := requireAdmin(actor); err != nil {
		return 0, err
	}
	return s.bookings.CountBookingsByStatus(ctx, status, now)
}

func (s *BookingService) GetSlotOverlaps(ctx context.Context, actor entities.User, in dto.GetSlotOverlaps) (*dto.SlotOverlaps, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, err
	}
	return loadSlotOverlaps(ctx, s.bookings, in.SpaceID, in.StartsAt, in.EndsAt, in.ExcludeBookingID)
}

func (s *BookingService) ListBusyBookingDays(ctx context.Context, month time.Time) ([]time.Time, error) {
	if month.IsZero() {
		return nil, errors.Validation(map[string]string{"month": "обязательное поле"})
	}
	from, to := utils.MonthRange(month)
	return s.bookings.ListBusyBookingDays(ctx, from, to)
}

func (s *BookingService) ListBookingsInRange(ctx context.Context, from, to time.Time) ([]entities.Booking, error) {
	if from.IsZero() || to.IsZero() || !to.After(from) {
		return nil, errors.Validation(map[string]string{"from": "укажите корректный интервал"})
	}
	return s.bookings.ListBookingsInRange(ctx, from, to, nil)
}

func (s *BookingService) WithdrawBooking(ctx context.Context, userID, bookingID int64, now time.Time) (*entities.Booking, error) {
	if _, err := s.ownBooking(ctx, userID, bookingID); err != nil {
		return nil, err
	}
	return s.bookings.WithdrawBooking(ctx, bookingID, userID, now)
}

func (s *BookingService) CancelBookingByUser(ctx context.Context, userID, bookingID int64, now time.Time) (*entities.Booking, error) {
	if _, err := s.ownBooking(ctx, userID, bookingID); err != nil {
		return nil, err
	}
	return s.bookings.CancelBooking(ctx, bookingID, userID, now, entities.CancelActorUser)
}

func (s *BookingService) RescheduleBooking(ctx context.Context, userID int64, in dto.RescheduleBooking, now time.Time) (*entities.Booking, error) {
	current, err := s.ownBooking(ctx, userID, in.BookingID)
	if err != nil {
		return nil, err
	}
	space, err := activeSpace(ctx, s.spaces, in.SpaceID)
	if err != nil {
		return nil, err
	}
	if current.CurrentStatus(now) != entities.BookingStatusApproved {
		return nil, errors.ErrInvalidTransition
	}
	if err := s.validateBookingInput(*space, in.StartsAt, in.EndsAt, current.Title, current.Purpose, current.PeopleCount, now); err != nil {
		return nil, err
	}

	pending, err := s.bookings.CountPendingBookingsByUser(ctx, current.UserID, now)
	if err != nil {
		return nil, err
	}
	if pending >= maxPendingBookings {
		return nil, errors.ErrTooManyPending
	}
	exists, err := s.bookings.HasPendingReschedule(ctx, current.BookingID)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, errors.Validation(map[string]string{"booking_id": "уже есть заявка на перенос"})
	}

	exclude := current.BookingID
	overlaps, err := loadSlotOverlaps(ctx, s.bookings, in.SpaceID, in.StartsAt, in.EndsAt, &exclude)
	if err != nil {
		return nil, err
	}
	if overlaps.HardConflict() {
		return nil, errors.ErrSlotConflict
	}

	return s.bookings.RescheduleBooking(ctx, in.BookingID, userID, now, in.SpaceID, in.StartsAt, in.EndsAt)
}

func (s *BookingService) ApproveBooking(ctx context.Context, actor entities.User, bookingID int64, now time.Time) (*entities.Booking, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, err
	}
	booking, err := s.bookings.GetBookingByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if booking.CurrentStatus(now) != entities.BookingStatusPending {
		return nil, errors.ErrInvalidTransition
	}
	exclude := booking.BookingID
	if booking.RescheduledFromID.Valid {
		exclude = booking.RescheduledFromID.Int64
	}
	overlaps, err := loadSlotOverlaps(ctx, s.bookings, booking.SpaceID, booking.StartsAt, booking.EndsAt, &exclude)
	if err != nil {
		return nil, err
	}
	if overlaps.HardConflict() {
		return nil, errors.ErrSlotConflict
	}
	approved, err := s.bookings.ApproveBooking(ctx, bookingID, actor.UserID, now)
	if err != nil {
		return nil, err
	}
	name, err := s.spaceName(ctx, approved.SpaceID)
	if err != nil {
		return approved, errors.WrapNotify(err)
	}
	return approved, s.notifyUser(ctx, approved.UserID, bookingApprovedMessage(name, *approved))
}

func (s *BookingService) RejectBooking(ctx context.Context, actor entities.User, bookingID int64, reason entities.RejectReason, now time.Time) (*entities.Booking, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, err
	}
	if strings.TrimSpace(reason.Text) == "" {
		return nil, errors.Validation(map[string]string{"reason_text": "укажите причину"})
	}
	rejected, err := s.bookings.RejectBooking(ctx, bookingID, actor.UserID, now, reason)
	if err != nil {
		return nil, err
	}
	name, err := s.spaceName(ctx, rejected.SpaceID)
	if err != nil {
		return rejected, errors.WrapNotify(err)
	}
	return rejected, s.notifyUser(ctx, rejected.UserID, bookingRejectedMessage(name, *rejected, reason.Text))
}

func (s *BookingService) CancelBookingByAdmin(ctx context.Context, actor entities.User, bookingID int64, now time.Time) (*entities.Booking, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, err
	}
	cancelled, err := s.bookings.CancelBooking(ctx, bookingID, actor.UserID, now, entities.CancelActorAdmin)
	if err != nil {
		return nil, err
	}
	name, err := s.spaceName(ctx, cancelled.SpaceID)
	if err != nil {
		return cancelled, errors.WrapNotify(err)
	}
	return cancelled, s.notifyUser(ctx, cancelled.UserID, bookingCancelledMessage(name, *cancelled))
}

func (s *BookingService) ReturnBookingToReview(ctx context.Context, actor entities.User, bookingID int64, now time.Time) (*entities.Booking, error) {
	if err := requireAdmin(actor); err != nil {
		return nil, err
	}
	return s.bookings.ReturnBookingToReview(ctx, bookingID, actor.UserID, now)
}

func (s *BookingService) ownBooking(ctx context.Context, userID, bookingID int64) (*entities.Booking, error) {
	booking, err := s.bookings.GetBookingByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if booking.UserID != userID {
		return nil, errors.ErrForbidden
	}
	return booking, nil
}

func (s *BookingService) validateBookingInput(space entities.Space, startsAt, endsAt time.Time, title, purpose string, peopleCount int, now time.Time) error {
	if err := validateSpaceTimeWindow(space, startsAt, endsAt, now); err != nil {
		return err
	}
	fields := map[string]string{}
	if n := utf8.RuneCountInString(title); n < 1 || n > 150 {
		fields["title"] = "от 1 до 150 символов"
	}
	if n := utf8.RuneCountInString(purpose); n < 1 || n > 150 {
		fields["purpose"] = "от 1 до 150 символов"
	}
	if peopleCount < 1 || peopleCount > space.Capacity {
		fields["people_count"] = "не больше вместимости помещения"
	}
	if len(fields) > 0 {
		return errors.Validation(fields)
	}
	return nil
}

func listCursor(raw string, limit int) (*time.Time, int64, int, error) {
	if limit < 0 || limit > dto.MaxListLimit {
		return nil, 0, 0, errors.Validation(map[string]string{"limit": "от 1 до 100"})
	}
	if raw == "" {
		return nil, 0, limit, nil
	}
	at, id, err := utils.DecodeCursor(raw)
	if err != nil {
		return nil, 0, 0, errors.Validation(map[string]string{"cursor": "некорректный курсор"})
	}
	return &at, id, limit, nil
}

func fetchLimit(limit int) int {
	if limit < 1 {
		return 0
	}
	return limit + 1
}

func clipBookingPage(items []entities.Booking, limit int, key func(entities.Booking) (time.Time, int64)) ([]entities.Booking, *string, error) {
	if limit < 1 || len(items) <= limit {
		return items, nil, nil
	}
	items = items[:limit]
	at, id := key(items[len(items)-1])
	cursor := utils.EncodeCursor(at, id)
	return items, &cursor, nil
}

func (s *BookingService) spaceName(ctx context.Context, spaceID int16) (string, error) {
	space, err := s.spaces.GetSpaceByID(ctx, spaceID)
	if err != nil {
		return "", err
	}
	return space.Name, nil
}

func (s *BookingService) notifyUser(ctx context.Context, userID int64, message string) error {
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		return errors.WrapNotify(err)
	}
	ids := allowedVKUserIDs([]entities.User{*user})
	if len(ids) == 0 {
		return nil
	}
	denied, err := s.notify.Notify(ctx, ids, message)
	for _, vkUserID := range denied {
		if vkUserID != user.VKUserID {
			continue
		}
		if _, dbErr := s.users.UpdateUserNotifications(ctx, user.UserID, false); dbErr != nil {
			return errors.WrapNotify(stderrors.Join(err, dbErr))
		}
	}
	return errors.WrapNotify(err)
}

func loadSlotOverlaps(ctx context.Context, bookings BookingRepository, spaceID int16, startsAt, endsAt time.Time, excludeBookingID *int64) (*dto.SlotOverlaps, error) {
	overlappingBookings, err := bookings.ListOverlappingBookings(ctx, spaceID, startsAt, endsAt, excludeBookingID)
	if err != nil {
		return nil, err
	}

	result := &dto.SlotOverlaps{}
	for _, booking := range overlappingBookings {
		if booking.Status == entities.BookingStatusApproved {
			result.Approved = append(result.Approved, booking)
			continue
		}
		result.Pending = append(result.Pending, booking)
	}
	return result, nil
}
