package cli

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// india is the time zone that months and days of credit are counted in.
var india = time.FixedZone("IST", 5*3600+1800)

var wholeRupees = regexp.MustCompile(`^₹?(\d{1,9})$`)

// rupees shows whole paise the way people in India read an amount: ₹17,500, or ₹1,00,000.50 when it is not whole rupees.
func rupees(paise int64) string {
	sign := ""
	if paise < 0 {
		sign, paise = "-", -paise
	}
	s := strconv.FormatInt(paise/100, 10)
	if head := len(s) - 3; head > 0 {
		grouped := s[head:]
		for ; head > 2; head -= 2 {
			grouped = s[head-2:head] + "," + grouped
		}
		s = s[:head] + "," + grouped
	}
	if rest := paise % 100; rest != 0 {
		s += fmt.Sprintf(".%02d", rest)
	}
	return sign + "₹" + s
}

// toPaise reads an amount in whole rupees, such as 500 or 1,000.
func toPaise(raw string) (int64, error) {
	m := wholeRupees.FindStringSubmatch(strings.ReplaceAll(raw, ",", ""))
	if m == nil {
		return 0, fmt.Errorf("give the amount in whole rupees, such as 500, not %q", raw)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	return n * 100, err
}

func years(n int) string {
	if n == 1 {
		return "1 year"
	}
	return fmt.Sprintf("%d years", n)
}
