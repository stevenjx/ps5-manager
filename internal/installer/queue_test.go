package installer

import (
	"testing"
	"time"

	"ps5-manager/internal/store"
)

func testPackage(id int64, titleID string) *store.Package {
	return &store.Package{ID: id, TitleID: titleID, Title: "Test " + titleID}
}

func TestQueueTakeIsPerHost(t *testing.T) {
	q := &CommandQueue{}
	q.Add("10.10.10.42", "t1", testPackage(1, "PPSA00001"))
	q.Add("10.10.10.43", "t2", testPackage(2, "PPSA00002"))

	// 42 只该拿到自己那条。
	got := q.Take("10.10.10.42")
	if got == nil || got.TaskID != "t1" {
		t.Fatalf("42 应拿到 t1，实际 %+v", got)
	}

	// 再问一次不能重复领取同一条。
	if again := q.Take("10.10.10.42"); again != nil {
		t.Fatalf("同一条命令被领了两次: %+v", again)
	}

	if other := q.Take("10.10.10.43"); other == nil || other.TaskID != "t2" {
		t.Fatalf("43 应拿到 t2，实际 %+v", other)
	}

	// 陌生地址什么都拿不到。
	if none := q.Take("10.10.10.99"); none != nil {
		t.Fatalf("陌生地址不该拿到命令: %+v", none)
	}
}

func TestQueueRemove(t *testing.T) {
	q := &CommandQueue{}
	cmd := q.Add("10.10.10.42", "t1", testPackage(1, "PPSA00001"))

	q.Remove(cmd.ID)
	if got := q.Take("10.10.10.42"); got != nil {
		t.Fatalf("删除后不该还能领取: %+v", got)
	}
	if len(q.List()) != 0 {
		t.Fatalf("队列应已清空，实际 %d", len(q.List()))
	}
}

func TestApplyMapsStepToItems(t *testing.T) {
	tm := &TaskManager{tasks: make(map[string]*InstallTask)}
	game := testPackage(1, "PPSA00001")
	dlcs := []store.Package{{ID: 2, TitleID: "PPSA00001", Title: "DLC A"}}
	task := tm.newTask("10.10.10.42", game, dlcs)
	tm.put(task)

	if task.Total != 2 {
		t.Fatalf("本体 + 1 个 DLC 应有 2 项，实际 %d", task.Total)
	}

	// 走到第 2 步：第 1 项算成功，第 2 项进行中。
	tm.Apply(task.ID, Report{Step: 2, Phase: "installing"})

	got, _ := tm.Get(task.ID)
	if got.State != StateRunning {
		t.Fatalf("State = %q，期望 running", got.State)
	}
	if got.Items[0].State != StateSuccess {
		t.Fatalf("第 1 项应已成功，实际 %q", got.Items[0].State)
	}
	if got.Items[1].State != StateRunning {
		t.Fatalf("第 2 项应进行中，实际 %q", got.Items[1].State)
	}

	// 主机说装完了。
	tm.Apply(task.ID, Report{Phase: "done"})

	got, _ = tm.Get(task.ID)
	if got.State != StateSuccess {
		t.Fatalf("State = %q，期望 success", got.State)
	}
	if got.Done != 2 || got.Failed != 0 {
		t.Fatalf("Done=%d Failed=%d，期望 2/0", got.Done, got.Failed)
	}
}

func TestApplyErrorMarksRestFailed(t *testing.T) {
	tm := &TaskManager{tasks: make(map[string]*InstallTask)}
	dlcs := []store.Package{
		{ID: 2, TitleID: "PPSA00001", Title: "DLC A"},
		{ID: 3, TitleID: "PPSA00001", Title: "DLC B"},
	}
	task := tm.newTask("10.10.10.42", testPackage(1, "PPSA00001"), dlcs)
	tm.put(task)

	tm.Apply(task.ID, Report{Step: 2, Phase: "error", Error: "磁盘已满"})

	got, _ := tm.Get(task.ID)
	if got.State != StateFailed {
		t.Fatalf("State = %q，期望 failed", got.State)
	}
	if got.Items[0].State != StateSuccess {
		t.Fatalf("第 1 项应已成功，实际 %q", got.Items[0].State)
	}
	if got.Items[1].Error != "磁盘已满" {
		t.Fatalf("出错项应带上原因，实际 %q", got.Items[1].Error)
	}
	// 后面的包不会再装，要标成中止而不是一直挂着 pending。
	if got.Items[2].State != StateFailed || got.Items[2].Error != "已中止" {
		t.Fatalf("第 3 项应为「已中止」，实际 %q / %q", got.Items[2].State, got.Items[2].Error)
	}
}

// 任务表原本只增不删，长期运行会把每次安装的完整明细留在内存里。
func TestTaskManagerEvictsOldTasks(t *testing.T) {
	tm := &TaskManager{tasks: make(map[string]*InstallTask)}

	for i := 0; i < maxRetainedTasks+50; i++ {
		task := tm.newTask("10.10.10.42", testPackage(int64(i), "PPSA00001"), nil)
		// 全部标成已结束，才允许被淘汰
		task.State = StateSuccess
		tm.put(task)
	}

	tm.mu.RLock()
	n := len(tm.tasks)
	tm.mu.RUnlock()
	if n != maxRetainedTasks {
		t.Errorf("任务表应被压到 %d 条，实际 %d", maxRetainedTasks, n)
	}
}

// 进行中的任务不能被淘汰，否则主机回报进度时找不到它，界面会永远停在中间。
func TestTaskManagerKeepsRunningTasks(t *testing.T) {
	tm := &TaskManager{tasks: make(map[string]*InstallTask)}

	running := tm.newTask("10.10.10.42", testPackage(1, "PPSA00001"), nil)
	running.StartedAt = running.StartedAt.Add(-24 * time.Hour) // 最老的
	running.State = StateRunning
	tm.put(running)

	for i := 0; i < maxRetainedTasks+50; i++ {
		task := tm.newTask("10.10.10.42", testPackage(int64(i+2), "PPSA00001"), nil)
		task.State = StateSuccess
		tm.put(task)
	}

	tm.mu.RLock()
	_, ok := tm.tasks[running.ID]
	tm.mu.RUnlock()
	if !ok {
		t.Error("进行中的任务被淘汰了，安装进度会丢失")
	}
}
