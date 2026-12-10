package owl

// Label 为节点的语义类型，是开放枚举：内置常量之外允许自定义值，
// 下游遇到不认识的值按 LabelUnknown 处理。
type Label string

// 内置的语义类型。
const (
	LabelTitle         Label = "title"          // 文档标题
	LabelSectionHeader Label = "section_header" // 章节标题
	LabelText          Label = "text"           // 正文段落
	LabelListItem      Label = "list_item"      // 列表项，父节点为列表容器
	LabelTable         Label = "table"          // 表格，内容在 Table 字段
	LabelPicture       Label = "picture"        // 图片，引用在 Media 字段
	LabelCode          Label = "code"           // 代码块或行内代码段
	LabelFormula       Label = "formula"        // 公式
	LabelGroup         Label = "group"          // 容器节点，语义在 Group 字段
	LabelUnknown       Label = "unknown"        // 无法识别的结构，原样携带不丢数据
)
