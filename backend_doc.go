package owl

import (
	"encoding/binary"
	"fmt"

	"github.com/3th1nk/owl/internal/cfb"
	docbin "github.com/3th1nk/owl/internal/doc"
)

// parseDOC 解析 Word 97-2003 二进制文档：FIB 选表流，片段表还原正文，
// 段落投影为文本节点。
func parseDOC(doc *Document, data []byte) error {
	f, err := cfb.Open(data)
	if err != nil {
		return err
	}
	wd, err := f.Stream("WordDocument")
	if err != nil {
		return fmt.Errorf("doc: %w", err)
	}
	tableName := "0Table"
	if len(wd) >= 0x0C {
		flags := binary.LittleEndian.Uint16(wd[0x0A:])
		if flags&0x0200 != 0 {
			tableName = "1Table"
		}
	}
	table, err := f.Stream(tableName)
	var paras []string
	if err != nil {
		other := "1Table"
		if tableName == "1Table" {
			other = "0Table"
		}
		if tb, err2 := f.Stream(other); err2 == nil {
			table = tb
		} else if len(wd) >= 2 && binary.LittleEndian.Uint16(wd) == 0xA5DC {
			// Word 6/95 无表流：正文直接存于 WordDocument 的 fcMin..fcMac。
			paras, err = docbin.ParseSimple(wd)
			if err != nil {
				return err
			}
			table = nil
		} else {
			return fmt.Errorf("doc: %w", err)
		}
	}
	if table != nil {
		paras, err = docbin.Parse(wd, table)
		if err != nil {
			return err
		}
	}
	for _, text := range paras {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelText
		n.Text = text
		doc.AddChild(doc.Root, id)
	}
	return nil
}
