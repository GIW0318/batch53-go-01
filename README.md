# batch53-go-game-other-05

- 模块路径：`gsb/batch53-go-game-other-05`
- 包名：`task`
- 源文件：`maintenance_window_director.go`
- 核心类型：`MaintenanceWindowDirector`

## 题面

版本维护当天，登录服在公告还没发完时就提前关了准入，部分玩家看到维护提示后被挡在门外；排空阶段运维手动开服，结果新登录的玩家和仍在战斗的玩家混在一起；维护结束回滚到上一阶段后，之前被踢下线的会话又被算成在线，在线人数统计对不上。范围是 gsb/batch53-go-game-other-05 的 maintenance_window_director.go，核心类型 MaintenanceWindowDirector，负责维护排期、阶段推进、登录闸门、会话排空、延长与回滚。

公开接口：NewMaintenanceWindowDirector(DirectorConfig) *MaintenanceWindowDirector；Schedule(id string, startAt, endAt time.Time) (Window, error)；Phase(string) (Phase, error)；Announce(string, int) error；CloseAdmission(string) error；Drain(string, int) (DrainResult, error)；Extend(string, time.Duration) error；Open(string) error；Rollback(string) error；Admit(string, string, bool) error；Allow(string, string) error；Query(string) (Window, error)；Snapshot() ([]byte, error)；Restore([]byte) error。

故障与边界：
1. 窗口标识为空、开始时刻不早于结束时刻、重复排期都必须拒绝，窗口总数有硬上限。
2. 公告级别只接受一到最高级别，级别必须严格递增，倒序或越级返回公告顺序错误。
3. 公告只能在开始时刻之前发布，第一次公告把窗口推进到预警阶段，之后不能回到排期阶段。
4. 关闭准入只能在预警阶段执行，从排期阶段直接关闭返回阶段顺序错误。
5. 关闭准入后，新账号只有在白名单内或已有在线会话时才允许登录，其余返回准入已关闭。
6. 排空只能在关闭准入之后开始，在线人数为零时立即完成，否则进入排空阶段并记录截止时刻。
7. 排空截止前再次排空仍返回未完成，截止后强制踢出剩余会话并进入关闭阶段。
8. 延长只接受正数，负数或零返回非法延长；延长同时顺延结束时刻与排空截止时刻，已关闭或已开服阶段不允许延长。
9. 提前开服只允许从关闭阶段（closed）回到开服阶段（open），排空阶段（draining）不得直接放行新登录。
10. 白名单账号在关闭阶段（closed）仍可登录，但不计入排空完成条件。
11. 回滚只回到上一阶段，排期阶段与预警阶段不可回滚；回滚不恢复已断开会话，只把准入闸门恢复到上一阶段。

硬约束：排期、公告、闸门查询与排空会从多个运维协程并发进入，阶段推进与白名单变更必须原子，任何一次准入查询都不能看到半更新的阶段；窗口数量、公告级别、排空超时、白名单人数与阶段历史都有硬上限；快照要保留阶段、时间点、白名单与排空进度，恢复后阶段历史与截止时刻必须与恢复前一致。

验收：go test ./... 的 15 条用例全部通过，不得修改测试、跳过用例或按固定输入写死返回值；并发排期与重启恢复需要自行验证；只做本地标准库实现。

## 运行

```bash
go test ./...
```

## 说明

本包只依赖 Go 标准库，入口类型与题面一致。`go test ./...` 覆盖 15 条用例；并发、快照恢复、重启续跑等场景需按题面自行构造验证。
