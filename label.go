package owl

// Label is the semantic type of a node. It is an open enum: custom values are
// allowed beyond the built-in constants; unknown values are treated as
// LabelUnknown downstream.
type Label string

// Built-in semantic types.
const (
	LabelTitle         Label = "title"          // document title
	LabelSectionHeader Label = "section_header" // section heading
	LabelText          Label = "text"           // body paragraph
	LabelListItem      Label = "list_item"      // list item; parent is the list container
	LabelTable         Label = "table"          // table; content in Table
	LabelPicture       Label = "picture"        // picture; reference in Media
	LabelCode          Label = "code"           // code block or inline code span
	LabelFormula       Label = "formula"        // formula
	LabelGroup         Label = "group"          // container node; semantics in Group
	LabelUnknown       Label = "unknown"        // unrecognized structure, carried as-is to avoid data loss
)
