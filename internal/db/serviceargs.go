// serviceargs.go holds the type and the checks for the argument lists of a
// project.

package db

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"unicode"
	"unicode/utf8"
)

// MaxServiceArgs caps the number of arguments in one list.
const MaxServiceArgs = 64

// MaxServiceArgLen caps the length of one argument, in bytes.
const MaxServiceArgLen = 1024

// ArgList is a list of arguments the project's binary runs with, stored as a JSON array.
type ArgList []string

// Scan reads the JSON array from the column. An empty column is no arguments.
func (a *ArgList) Scan(src any) error {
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
		return fmt.Errorf("argument list: cannot scan %T", src)
	}
	if len(raw) == 0 {
		*a = nil
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("argument list: stored value is not a JSON array of strings: %w", err)
	}
	*a = out
	return nil
}

// Value writes the list as a JSON array. No arguments is "[]".
func (a ArgList) Value() (driver.Value, error) {
	b, err := json.Marshal([]string(a.orEmpty()))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// MarshalJSON writes no arguments as [], not null.
func (a ArgList) MarshalJSON() ([]byte, error) {
	return json.Marshal([]string(a.orEmpty()))
}

func (a ArgList) orEmpty() ArgList {
	if a == nil {
		return ArgList{}
	}
	return a
}

// ValidateServiceArgs refuses a list that a systemd unit or a brew formula cannot carry.
func ValidateServiceArgs(args []string) error {
	return ValidateArgs("service_args", args)
}

// ValidateInstallArgs refuses an install_args list that a maintainer script cannot carry.
func ValidateInstallArgs(args []string) error {
	return ValidateArgs("install_args", args)
}

// ValidateRemoveArgs refuses a remove_args list that a maintainer script cannot carry.
func ValidateRemoveArgs(args []string) error {
	return ValidateArgs("remove_args", args)
}

// ValidateArgs checks the list of the setting that field names. An argument
// must be valid UTF-8, not empty, and free of control characters.
func ValidateArgs(field string, args []string) error {
	if len(args) > MaxServiceArgs {
		return fmt.Errorf("%s has %d arguments, over the limit of %d", field, len(args), MaxServiceArgs)
	}
	for i, arg := range args {
		if arg == "" {
			return fmt.Errorf("%s[%d] is empty", field, i)
		}
		if len(arg) > MaxServiceArgLen {
			return fmt.Errorf("%s[%d] is %d bytes, over the %d byte limit", field, i, len(arg), MaxServiceArgLen)
		}
		if !utf8.ValidString(arg) {
			return fmt.Errorf("%s[%d] is not valid UTF-8", field, i)
		}
		for _, r := range arg {
			if unicode.IsControl(r) {
				return fmt.Errorf("%s[%d] %q contains the control character %U", field, i, arg, r)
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
	return d.q.SetProjectServiceArgs(ctx, SetProjectServiceArgsParams{ServiceArgs: ArgList(args), ID: id})
}

// SetProjectInstallArgs stores the arguments the deb's postinst runs the
// binary with. An empty list clears them. An invalid list stores nothing.
func (d *DB) SetProjectInstallArgs(ctx context.Context, id int64, args []string) error {
	if err := ValidateInstallArgs(args); err != nil {
		return err
	}
	return d.q.SetProjectInstallArgs(ctx, SetProjectInstallArgsParams{InstallArgs: ArgList(args), ID: id})
}

// SetProjectRemoveArgs stores the arguments the deb's prerm runs the binary
// with. An empty list clears them. An invalid list stores nothing.
func (d *DB) SetProjectRemoveArgs(ctx context.Context, id int64, args []string) error {
	if err := ValidateRemoveArgs(args); err != nil {
		return err
	}
	return d.q.SetProjectRemoveArgs(ctx, SetProjectRemoveArgsParams{RemoveArgs: ArgList(args), ID: id})
}
