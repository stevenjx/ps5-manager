package server

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestEmbeddedScriptSyntax 校验内嵌前端脚本的语法。
//
// 为什么需要这个测试：整个桌面端是一个巨大的单个 <script>，任何一处
// 重复的 const（例如同一个深链变量声明两次）都会让**整段脚本解析失败**——
// 页面骨架照常渲染，但所有按钮失效、列表一片空白。Go 编译和普通单元测试
// 都发现不了这类问题，只能交给真正的 JS 解析器。
//
// 依赖 node：找不到时跳过（GitHub Actions 的 ubuntu-latest 自带 node）。
func TestEmbeddedScriptSyntax(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("未安装 node，跳过前端脚本语法检查")
	}
	dir := t.TempDir()
	check := func(name, body string) {
		t.Helper()
		if strings.TrimSpace(body) == "" {
			return
		}
		f := filepath.Join(dir, name+".js")
		if werr := os.WriteFile(f, []byte(body), 0o644); werr != nil {
			t.Fatalf("写入临时脚本失败: %v", werr)
		}
		if out, cerr := exec.Command(node, "--check", f).CombinedOutput(); cerr != nil {
			t.Fatalf("%s 语法错误（会导致整个页面 JS 失效）:\n%s", name, out)
		}
	}

	// 1) 桌面端内嵌脚本
	scripts := regexp.MustCompile(`(?s)<script[^>]*>(.*?)</script>`).FindAllStringSubmatch(indexHTML, -1)
	if len(scripts) == 0 {
		t.Fatal("indexHTML 中没有找到 <script> 块")
	}
	for i, m := range scripts {
		check(fmt.Sprintf("index-inline-%d", i), m[1])
	}

	// 2) TV 端独立脚本
	tvJS, rerr := assetsFS.ReadFile("assets/tv/tv-app.js")
	if rerr != nil {
		t.Fatalf("读取 tv-app.js 失败: %v", rerr)
	}
	check("tv-app", string(tvJS))
}
