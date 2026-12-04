package eventlog

import (
	"context"
	"database/sql"
	"reflect"
	"sync"

	"github.com/pkg/errors"
	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

// interruptWhenDone interrupts SQLite on conn once ctx is done, until the
// returned stop function is called. The driver interrupts a query only while
// QueryContext runs, so without this a query whose first row arrives in time
// could keep stepping through later rows long after its deadline.
func interruptWhenDone(ctx context.Context, conn *sql.Conn) (func(), error) {
	var handle uintptr
	err := conn.Raw(func(driverConn any) error {
		var err error
		handle, err = sqliteHandle(driverConn)
		return err
	})
	if err != nil {
		return nil, err
	}
	// The mutex keeps a late interrupt from reaching a statement that runs
	// after stop returns, such as the next query on a pooled connection.
	var mu sync.Mutex
	stopped := false
	stopInterrupt := context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			return
		}
		tls := libc.NewTLS()
		defer tls.Close()
		sqlite3.Xsqlite3_interrupt(tls, handle)
	})
	return func() {
		stopInterrupt()
		mu.Lock()
		stopped = true
		mu.Unlock()
	}, nil
}

// sqliteHandle returns the sqlite3 handle of a modernc.org/sqlite
// connection, which the driver does not export.
func sqliteHandle(driverConn any) (uintptr, error) {
	value := reflect.ValueOf(driverConn)
	if value.Kind() == reflect.Pointer && !value.IsNil() && value.Elem().Kind() == reflect.Struct {
		field := value.Elem().FieldByName("db")
		if field.IsValid() && field.Kind() == reflect.Uintptr && field.Uint() != 0 {
			return uintptr(field.Uint()), nil
		}
	}
	return 0, errors.Errorf("cannot interrupt queries on SQLite driver connection %T", driverConn)
}
