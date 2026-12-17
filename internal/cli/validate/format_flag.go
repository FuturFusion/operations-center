package validate

import (
	"fmt"
	"strings"
)

func FormatFlag(value string) error {
	fields := strings.SplitN(value, ",", 2)
	format := fields[0]

	var options []string
	if len(fields) == 2 {
		options = strings.Split(fields[1], ",")
		for _, option := range options {
			switch option {
			case "noheader", "header":
			default:
				return fmt.Errorf(`Invalid option for flag "--format": %q`, option)
			}
		}
	}

	switch format {
	case "csv", "json", "table", "yaml", "compact":
	default:
		return fmt.Errorf(`Invalid value for flag "--format": %q`, format)
	}

	return nil
}

// FormatFlagUsage is the help text of the --format flag of list commands.
const FormatFlagUsage = `Format (csv|json|table|yaml|compact). Add ",noheader" to hide the header. Add ",header" to show the header for csv, for example csv,header`
