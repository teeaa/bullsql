package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/dustin/go-humanize"

	"bullsql/internal/db"
)

var rowLimits = []int{100, 1000, 10000, 100000}

// address says where a connection leads, such as host:3306/database or the name of a file. Port 0 is left out.
func address(c db.Connection, port int) string {
	switch engineOf(c.Engine).form {
	case "file":
		if c.File == "" {
			return ""
		}
		return fileName(c.File)
	case "aws":
		return cmp.Or(c.Profile, c.Region)
	}
	out := c.Host
	if port != 0 && !strings.Contains(c.Host, "://") {
		out += fmt.Sprintf(":%d", port)
	}
	if c.Database != "" {
		out += "/" + c.Database
	}
	return out
}

// defaultName names a connection by where it leads, such as user@host:3307/database (mysql).
func defaultName(c db.Connection) string {
	e, port := engineOf(c.Engine), c.Port
	if port == e.port {
		port = 0
	}
	where := address(c, port)
	if e.form == "server" && c.User != "" {
		where = c.User + "@" + where
	}
	if where == "" {
		return ""
	}
	return where + " (" + e.short + ")"
}

// nextName gives Query 1, Query 2 and so on: the first one that is free.
func nextName(prefix string, taken []string) string {
	for n := 1; ; n++ {
		if name := fmt.Sprintf("%s %d", prefix, n); !slices.Contains(taken, name) {
			return name
		}
	}
}

func count(n int64, one string) string {
	if n != 1 {
		one += "s"
	}
	return humanize.Comma(n) + " " + one
}

// summary says what a query did.
func summary(r *db.ResultView) string {
	var out string
	switch {
	case len(r.Columns) > 0 || r.Rows != nil: // MongoDB and DynamoDB have no columns without rows
		out = count(int64(len(r.Rows)), "row") + " returned"
	case r.Affected < 0:
		out = "Done"
	default:
		out = count(r.Affected, "row") + " affected"
	}
	out += " in " + humanize.Comma(r.DurationMS) + " ms"
	if r.Truncated {
		out += ", more available"
	}
	if r.Notice != "" {
		out += ". " + r.Notice
	}
	return out
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }
