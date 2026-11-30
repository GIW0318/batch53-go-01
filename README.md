# batch53-go-safety-net-05

- 模块路径：`gsb/batch53-go-safety-net-05`
- 包名：`task`
- 实现文件：`ble_pairing_warden.go`
- 测试文件：`tests/test_ble_pairing_warden_test.go`（恰好 15 条用例）

## 题面

耳机产线换用新的配对组件后接连收到投诉：要求输入确认的配对被静默降级成免确认方式，攻击者可以中间人接入；同一账号重复配对后旧绑定没有失效，设备同时被两条绑定记录认领；隐私地址重连还会把原始地址写进日志，合规审计直接不过，客服只能让用户删掉设备重配，重配后又出现同样的降级。问题集中在 gsb/batch53-go-safety-net-05 的 ble_pairing_warden.go，类型 BlePairingWarden 需要重新实现，包名为 task，模块路径保持不变。

对外能力如下：NewBlePairingWarden(PairingConfig) *BlePairingWarden；BeginPairing(peerIdentity string, req PairingRequest) (PairingSession, error)；SelectMethod(sessionID string, method PairingMethod) (PairingSession, error)；SubmitKeys(sessionID string, keys KeyMaterial) (PairingSession, error)；CompleteBonding(sessionID string) (Bond, error)；FailPairing(sessionID, reason string) error；ResolveAddress(address string) (Resolution, error)；DeleteBond(peerIdentity string) error；FailureCount(peerIdentity string) (int, error)；BondFor(peerIdentity string) (Bond, bool)；ClearFailures(peerIdentity string) error；Snapshot() ([]byte, error) 与 Restore([]byte) error。

需要同时满足的边界：
1. 身份或地址为空不能开始配对，可选方法为空也不能开始；
2. 配对必须按选方法、交密钥、写绑定的顺序推进，跳步或重复执行一律报错；
3. 要求中间人防护的配对不得选择免确认方式，选中即拒绝且会话保持原状态；
4. 只能选择发起时声明支持的方法，未声明的方法一律拒绝；
5. 密钥材料三个字段长度固定为确认十六字节、协商三十二字节、分发十六字节，任一不符整体拒绝且不推进状态；
6. 绑定按身份唯一，同一身份的新绑定整体替换旧绑定，不允许两条并存；
7. 绑定总量有上限，达到上限后新身份绑定拒绝，已有绑定不受影响；
8. 失败次数按身份累计，达到上限后该身份的新配对一律拒绝，必须由运维清除计数才能恢复；
9. 配对成功要清零该身份的失败次数；删除绑定也要清零并允许重新配对；
10. 并发完成同一身份的两次配对只能有一个赢家，输家拿到明确冲突，不能后写覆盖先写；
11. 配对失败后临时密钥立即清除，不能留给下一次会话复用；
12. 同一身份用可解析隐私地址重连时要能命中已有绑定，解析结果不得带出原始地址。

硬约束：同一身份的绑定写入与失败计数更新必须原子，并发配对不能出现两条绑定或计数丢失；会话状态只能单向推进，终态不再接受任何操作。快照要恢复绑定、地址索引与失败计数，快照超限报错，恢复损坏内容报错。绑定总量、单身份绑定数恒为一条、失败次数与快照大小都是硬上限，超限只能拒绝。绑定与地址索引一经写入就要能被审计追溯，删除后不得残留可解析关系。

验收：go test ./... 的 15 条用例必须全过，测试不得改动、跳过或按固定输入写死；并发配对、失败锁定与快照恢复自行验证；只做本地实现。

## 运行方式

在题目目录执行：

```bash
go build ./...
go vet ./...
go test ./...
```

测试只依赖 Go 1.23 标准库，不需要网络。
