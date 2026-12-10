package rules

import (
	"reflect"
	"testing"
)

func TestPyOpenLines(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []int
	}{
		{"缺 encoding", "open('a.txt')\n", []int{1}},
		{"带 encoding", "open('a.txt', encoding='utf-8')\n", nil},
		{"encoding 在多行实参末尾", "with open(\n    'a.txt',\n    encoding='utf-8',\n) as f:\n    pass\n", nil},
		{"二进制模式位置实参", "open('a', 'rb')\nopen(\"b\", \"wb\")\nopen('c', 'r+b')\nopen('d', 'w+b')\nopen('e', 'ab')\nopen('f', 'xb')\n", nil},
		{"二进制模式关键字实参", "open('a', mode='rb')\nopen('a', mode=\"br\")\n", nil},
		{"文件名恰为 rb 不是模式", "open('rb')\n", []int{1}},
		{"第三个字符串不是模式", "open('a', None, 'rb')\n", []int{1}},
		{"整行注释", "# open('a.txt')\n", nil},
		{"行尾注释", "x = 1  # open('a.txt')\n", nil},
		{"字符串字面量内", "s = \"open('a.txt')\"\n", nil},
		{"三引号文档字符串内", "\"\"\"\nopen('a.txt')\n\"\"\"\n", nil},
		{"原始与前缀字符串内", "a = r'open(1)'\nb = b\"open(1)\"\nc = f'open(1)'\nd = rb'open(1)'\ne = B'''open(1)'''\n", nil},
		{"转义引号不提前结束字符串", "s = 'it\\'s open(1) here'\n", nil},
		{"对象方法不检查", "zf.open('a')\nPath('a').open()\nwebbrowser.open(url)\nos.open('a', 0)\n", nil},
		{"io.open 是内建别名", "import io\nio.open('a')\n", []int{2}},
		{"函数定义不检查", "def open(path):\n    return path\nasync def open(p):\n    pass\n", nil},
		{"裸 open 不是调用", "readers = [open, str]\n", nil},
		{"多行调用缺 encoding", "with open(\n    'a.txt',\n) as f:\n    pass\n", []int{1}},
		{"嵌套调用的 encoding 不算", "open(foo(encoding=1))\n", []int{1}},
		{"嵌套调用的 rb 不是模式", "open(join('rb', 'x'))\n", []int{1}},
		{"同一行两个调用只报一次", "open('a') if x else open('b', encoding='utf-8')\n", []int{1}},
		{"行号", "x = 1\ny = 2\nopen('a')\n", []int{3}},
		{"三引号字符串后的行号", "s = '''\n\n'''\nopen('a')\n", []int{4}},
		{"行内豁免", "open('a')  # exdevai:allow-utf8\n", nil},
		{"空调用不报", "open()\n", nil},
		{"关键字传文件名缺 encoding 仍报", "open(file='a.txt')\n", []int{1}},
		{"文本模式关键字实参缺 encoding 仍报", "open('a', mode='r')\n", []int{1}},
		{"逐个调用独立判断", "a = open('x')\nb = open('y', encoding='utf-8')\nc = open('z')\n", []int{1, 3}},
		{"带 BOM 的文件首行", "\xef\xbb\xbfopen('a')\n", []int{1}},
		{"调用内的多行字符串不影响后续行号", "x = open('''\n\n''')\ny = open('a')\n", []int{1, 4}},
	}
	for _, c := range cases {
		if got := pyOpenLines(c.src); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: pyOpenLines = %v, 期望 %v\n源码:\n%s", c.name, got, c.want, c.src)
		}
	}
}
