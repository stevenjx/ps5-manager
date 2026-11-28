// Package fsprobe 回答「这个文件还在不在」，并给每次询问设一个上限。
//
// 游戏目录常从 NAS 挂载而来（CIFS/NFS）。服务器一旦失联，stat 可能几十秒不返回，
// 甚至永远不返回：实测一台 QNAP 断电后，28 个 goroutine 全卡在 os.Stat 的 syscall 里，
// 而调用方——HTTP 处理器和目录监测——就此永久停摆，只能重启进程。
//
// 所以每次探测都有超时；超时之后的一小段时间里不再发起系统调用，直接判定不可用。
// 没有这段「熔断」，每次轮询都会为每个路径留下一个卡住的 goroutine，
// 断开一分钟就能攒出上千个。
package fsprobe

import (
	"errors"
	"os"
	"sync/atomic"
	"time"
)

const (
	// Timeout 单次探测的上限。本地文件系统是微秒级，这个值只用来截断「服务器不答」。
	Timeout = 2 * time.Second
	// Cooldown 探测超时后，在这段时间内直接判定存储不可用，不再发起系统调用。
	Cooldown = 15 * time.Second
)

// ErrUnavailable 表示存储在这段时间内被判定为不可用。
var ErrUnavailable = errors.New("fsprobe: the storage is not answering")

// downUntil 判定不可用的截止时间（UnixNano，0 表示正常）。
var downUntil atomic.Int64

// Down 报告存储当前是否被判定为不可用。
func Down() bool {
	until := downUntil.Load()
	return until != 0 && time.Now().UnixNano() < until
}

func markDown() {
	downUntil.Store(time.Now().Add(Cooldown).UnixNano())
}

type result struct {
	info os.FileInfo
	err  error
}

// Stat 返回 path 的信息；存储不可用或探测超时时返回 ErrUnavailable。
//
// 超时的那个 goroutine 会一直挂着，直到挂载恢复或内核放弃——这是无法避免的，
// 系统调用本身没有超时接口。它不会再占用调用方，也不会占住调用方持有的任何锁。
func Stat(path string) (os.FileInfo, error) {
	if Down() {
		return nil, ErrUnavailable
	}
	done := make(chan result, 1) // 带缓冲：超时之后那个 goroutine 仍能自己退出
	go func() {
		info, err := os.Stat(path)
		done <- result{info, err}
	}()
	select {
	case r := <-done:
		return r.info, r.err
	case <-time.After(Timeout):
		markDown()
		return nil, ErrUnavailable
	}
}

// Exists 报告 path 是否存在。探测不了时按「不存在」处理，与「文件已被删除」一致，
// 这样界面上不会出现已经打不开的条目。
func Exists(path string) bool {
	_, err := Stat(path)
	return err == nil
}
