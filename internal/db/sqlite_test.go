package db

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// A query with dates is run again to read them as stored, and that can fail too.
func TestSQLiteDatesReportAFailedSecondRead(t *testing.T) {
	calls := 0
	name := fmt.Sprintf("works_once_%d", time.Now().UnixNano()) // the driver refuses a name twice, as with -count=2
	sqlite.MustRegisterScalarFunction(name, 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		if calls++; calls > 1 {
			return nil, errors.New("second read failed")
		}
		return int64(1), nil
	})
	c := fresh(t, "sqlite", 1)[0]
	runAll(t, c, "CREATE TABLE t (d DATE); INSERT INTO t VALUES ('2024-02-29')")
	s := c.Session()
	defer s.Close()
	if _, err := s.Run(t.Context(), "SELECT d, "+name+"() FROM t", 10); err == nil || !strings.Contains(err.Error(), "second read failed") {
		t.Errorf("got %v", err)
	}
	if calls != 3 {
		t.Errorf("the query ran %d times, not 3", calls)
	}
}

func TestLargeFloatKeysCanBeEdited(t *testing.T) {
	c := fresh(t, "sqlite", 1)[0]
	s := c.Session()
	defer s.Close()
	// The shortest digits of this key, written as a whole number, are a different number.
	runAll(t, c, "CREATE TABLE t (id REAL PRIMARY KEY, n INT); INSERT INTO t VALUES (1152921504606846976.0, 1)")
	if row, err := s.UpdateRow(t.Context(), run(t, s, "SELECT * FROM t"), 0, []Change{{1, text("2")}}); err != nil || cellText(row[1]) != "2" {
		t.Errorf("got %v, %v", row, err)
	}
}
