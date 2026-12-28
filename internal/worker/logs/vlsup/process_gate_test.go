package vlsup

import (
	"fmt"
	"net"
	"os"
	"time"
)

// 为测试进程单独建立就绪通道，不依赖 stdout、日志格式或轮询间隔。
// 由系统分配端口并保持监听，保证子进程安装信号处理后才允许父进程推进。
func childGate() (*net.TCPListener, error) {
	return net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
}

func gateEnv(l *net.TCPListener) string {
	return "JM_TEST_VL_READY=" + l.Addr().String()
}

func waitForChild(l *net.TCPListener, proc Process) (*net.TCPConn, error) {
	if err := l.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return nil, err
	}
	link, err := l.AcceptTCP()
	if err != nil {
		_ = proc.Stop(100 * time.Millisecond)
		return nil, fmt.Errorf("测试子进程未发出就绪通知: %w", err)
	}
	return link, nil
}

// 返回的连接也可以用作测试控制的退出信号。
func notifyParent() net.Conn {
	link, err := net.DialTimeout("tcp4", os.Getenv("JM_TEST_VL_READY"), 10*time.Second)
	if err != nil {
		os.Exit(10)
	}
	return link
}
