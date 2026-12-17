package owl

import "testing"

func TestParseCSV(t *testing.T) {
	doc := parseSource(t, "数据.csv", "姓名,年龄\n张三,30\n李四,25\n")
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("子节点数 = %d, 期望 1", len(root.Children))
	}
	n := doc.Node(root.Children[0])
	if n.Type != LabelTable {
		t.Fatalf("节点类型 = %q, 期望 %q", n.Type, LabelTable)
	}
	td := n.Table
	if td == nil {
		t.Fatal("Table 为空")
	}
	if td.Rows != 3 || td.Cols != 2 {
		t.Errorf("表格规模 = %dx%d, 期望 3x2", td.Rows, td.Cols)
	}
	if !td.Cells[0][0].Header || !td.Cells[0][1].Header {
		t.Error("首行应全部为表头")
	}
	if td.Cells[1][0].Header {
		t.Error("数据行不应为表头")
	}
	if td.Cells[1][0].Text != "张三" || td.Cells[1][1].Text != "30" {
		t.Errorf("数据行内容不符: %+v", td.Cells[1])
	}
}

func TestParseCSVQuoting(t *testing.T) {
	// 引号内的逗号与换行不应切断单元格；短行补空单元格。
	doc := parseSource(t, "引号.csv", "a,b\n\"含,逗号\",\"含\n换行\"\n短\n")
	td := doc.Node(doc.Node(doc.Root).Children[0]).Table
	if td.Cols != 2 {
		t.Fatalf("列数 = %d, 期望 2", td.Cols)
	}
	if td.Cells[1][0].Text != "含,逗号" {
		t.Errorf("引号内逗号处理错误: %q", td.Cells[1][0].Text)
	}
	if td.Cells[1][1].Text != "含\n换行" {
		t.Errorf("引号内换行处理错误: %q", td.Cells[1][1].Text)
	}
	if td.Cells[2][0].Text != "短" || td.Cells[2][1].Text != "" {
		t.Errorf("短行应补空单元格: %+v", td.Cells[2])
	}
}

func TestParseTSV(t *testing.T) {
	doc := parseSource(t, "数据.tsv", "姓名\t年龄\n张三\t30\n李四\t25\n")
	if doc.Format != FormatTSV {
		t.Fatalf("Format = %q, 期望 tsv", doc.Format)
	}
	if doc.Source.MIME != "text/tab-separated-values" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	n := doc.Node(doc.Node(doc.Root).Children[0])
	if n.Type != LabelTable || n.Table == nil {
		t.Fatalf("应为表格节点: %+v", n)
	}
	td := n.Table
	if td.Rows != 3 || td.Cols != 2 {
		t.Errorf("表格规模 = %dx%d, 期望 3x2", td.Rows, td.Cols)
	}
	if td.Cells[0][0].Text != "姓名" || td.Cells[0][1].Text != "年龄" || !td.Cells[0][0].Header {
		t.Errorf("表头不符: %+v", td.Cells[0])
	}
	if td.Cells[1][0].Text != "张三" || td.Cells[1][1].Text != "30" {
		t.Errorf("数据行不符: %+v", td.Cells[1])
	}
}
