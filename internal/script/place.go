package script

import (
	"fmt"
	"slices"
	"strings"
)

type _Place struct {
	path     string
	problems *[]string
}

func (place _Place) key(name string) _Place {
	if place.path == "" {
		return _Place{path: name, problems: place.problems}
	}
	return _Place{path: place.path + "." + name, problems: place.problems}
}

func (place _Place) index(index int) _Place {
	return _Place{path: fmt.Sprintf("%s[%d]", place.path, index), problems: place.problems}
}

func (place _Place) report(format string, arguments ...any) {
	*place.problems = append(*place.problems, place.path+": "+fmt.Sprintf(format, arguments...))
}

func (place _Place) requireText(name string, text string) {
	if text == "" {
		place.report("%s is missing", name)
	}
}

func (place _Place) requirePositive(name string, number int) {
	if number <= 0 {
		place.report("%s is missing", name)
	}
}

func (place _Place) requireExactlyOne(declared map[string]bool) {
	var present []string
	for name, isDeclared := range declared {
		if isDeclared {
			present = append(present, name)
		}
	}
	slices.Sort(present)
	switch len(present) {
	case 1:
	case 0:
		all := make([]string, 0, len(declared))
		for name := range declared {
			all = append(all, name)
		}
		slices.Sort(all)
		place.report("declares none of %s; it declares exactly one", strings.Join(all, ", "))
	default:
		place.report("declares %s; it declares exactly one", strings.Join(present, " and "))
	}
}
