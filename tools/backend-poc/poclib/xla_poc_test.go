//go:build owl_xla

// go-xla(PJRT/StableHLO)后端 PoC。构建依赖 -tags owl_xla 与临时引入的
// github.com/gomlx/go-xla,由 tools/backend-poc/run.sh xla 编排(含依赖
// 恢复)。首次运行若无插件,auto-install 会自动下载 CPU PJRT 插件
// (pjrt-cpu-binaries;网络不稳的机器先手动安装到缺省库目录再跑,并以
// GOMLX_NO_AUTO_INSTALL=1 禁用自动下载,见 ../README.md)。

package poclib

import (
	"os"
	"testing"

	xla "github.com/gomlx/go-xla/compute/xla"
	_ "github.com/gomlx/go-xla/compute/xla/autoinstall"
)

func TestBackendPOCXLA(t *testing.T) {
	cfg := os.Getenv("OWL_POC_XLA_CONFIG") // 例 "cpu" / "xla:cpu,shared_buffers";空为缺省插件
	b, err := xla.New(cfg)
	if err != nil {
		t.Skipf("xla 后端构造失败(插件未装/平台不支持): %v", err)
	}
	defer b.Finalize()
	Run(poclibLogger{t}, b, ModelsDir(""))
}

// poclibLogger 把 Run 的输出路由到 t.Logf(-test.v 可见)。
type poclibLogger struct{ t *testing.T }

func (l poclibLogger) Printf(format string, args ...any) {
	l.t.Logf(format, args...)
}
