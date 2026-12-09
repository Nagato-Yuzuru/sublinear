package guard

//go:generate go tool go-enum --nocase --marshal --values

// Category is the kind of a workflow status. Linear fixes the set; teams
// name their own statuses within each. [ParseCategory] reads Linear's name
// for a category; the zero value is not one of Linear's.
//
// ENUM(unspecified, triage, backlog, unstarted, started, completed, canceled, duplicate)
type Category int
