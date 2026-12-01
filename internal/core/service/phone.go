package service

import "strings"

func normalizeBookingPhone(raw string) (string, bool) {
	var compact strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r >= '0' && r <= '9', r == '+':
			compact.WriteRune(r)
		case r == ' ', r == '\u00a0', r == '(', r == ')', r == '-':
			// Ignore phone formatting separators.
		default:
			return "", false
		}
	}
	phone := compact.String()
	if len(phone) == 11 && phone[0] == '8' {
		phone = "+7" + phone[1:]
	}
	if len(phone) != 12 || !strings.HasPrefix(phone, "+7") {
		return "", false
	}
	for _, c := range phone[2:] {
		if c < '0' || c > '9' {
			return "", false
		}
	}
	return phone, true
}
