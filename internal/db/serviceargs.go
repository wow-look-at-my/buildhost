// serviceargs.go holds the type and the checks for projects.service_args.

package db

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"unicode"
	"unicode/utf8"
)

// MaxServiceArgs caps the number of service arguments.
const MaxServiceArgs = 64

// MaxServiceArgLen caps the length of one service argument, in bytes.
const MaxServiceArgLen = 1024

// ServiceArgs is the list of arguments the project's service runs its binary with.
type ServiceArgs []string

// Scan reads the JSON array from the column. An empty column is no arguments.
func (a *ServiceArgs) Scan(src any) error {
	var raw []byte
	switch v := src.(type) {
	case nil:
		*a = nil
		return nil
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return fmt.Errorf("service_args: cannot scan %T", src)
	}
	if len(raw) == 0 {
		*a = nil
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("service_args: stored value is not a JSON array of strings: %w", err)
	}
	*a = out
	return nil
}

// Value writes the list as a JSON array. No arguments is "[]".
func (a ServiceArgs) Value() (driver.Value, error) {
	b, err := json.Marshal([]string(a.orEmpty()))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// MarshalJSON writes no arguments as [], not null.
func (a ServiceArgs) MarshalJSON() ([]byte, error) {
	return json.Marshal([]string(a.orEmpty()))
}

func (a ServiceArgs) orEmpty() ServiceArgs {
	if a == nil {
		return ServiceArgs{}
	}
	return a
}

// ValidateServiceArgs refuses a list that a systemd unit or a brew formula cannot carry.
// An argument must be valid UTF-8, not empty, and free of control characters.
func ValidateServiceArgs(args []string) error {
	if len(args) > MaxServiceArgs {
		return fmt.Errorf("service_args has %d arguments, over the limit of %d", len(args), MaxServiceArgs)
	}
	for i, arg := range args {
		if arg == "" {
			return fmt.Errorf("service_args[%d] is empty", i)
		}
		if len(arg) > MaxServiceArgLen {
			return fmt.Errorf("service_args[%d] is %d bytes, over the %d byte limit", i, len(arg), MaxServiceArgLen)
		}
		if !utf8.ValidString(arg) {
			return fmt.Errorf("service_args[%d] is not valid UTF-8", i)
		}
		for _, r := range arg {
			if unicode.IsControl(r) {
				return fmt.Errorf("service_args[%d] %q contains the control character %U", i, arg, r)
			}
		}
	}
	return nil
}

// SetProjectServiceArgs stores the arguments of the project's service. An
// empty list clears them. An invalid list is an error, and nothing is stored.
func (d *DB) SetProjectServiceArgs(ctx context.Context, id int64, args []string) error {
	if err := ValidateServiceArgs(args); err != nil {
		return err
	}
	return d.q.SetProjectServiceArgs(ctx, SetProjectServiceArgsParams{ServiceArgs: ServiceArgs(args), ID: id})
}
