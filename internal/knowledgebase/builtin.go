package knowledgebase

import (
	"embed"
	"io/fs"
)

//go:embed builtin/*.md
var builtinRaw embed.FS

// BuiltinFS 返回只读内置共享经验卡文件系统（根目录直接包含 *.md）。
func BuiltinFS() fs.FS {
	sub, err := fs.Sub(builtinRaw, "builtin")
	if err != nil {
		panic("knowledgebase: builtin sub fs: " + err.Error())
	}
	return sub
}
