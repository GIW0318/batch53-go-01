# batch53-go-infra-cloud-05 / queue_visibility_broker

模块路径：`gsb/batch53-go-infra-cloud-05`
包名：`task`
实现文件：`queue_visibility_broker.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud-05` 导入实现）

## 题面

客服工单队列在促销日出现怪现象：消费者处理到一半进程重启，旧句柄失效，另一个消费者还能正常接手，但值班脚本却用旧句柄把刚被接手的消息删了；另一些消息每次都被重投，投递次数早已超过上限却还在队列里打转；还有一次扩容把可见性延长到队列允许之外，整批消息的租约被一起改坏。问题落在模块 gsb/batch53-go-infra-cloud-05 的 queue_visibility_broker.go，包名为 task，类型 QueueVisibilityBroker，测试经 gsb/batch53-go-infra-cloud-05 导入。

关键方法签名保持如下：

NewQueueVisibilityBroker(cfg BrokerConfig) *QueueVisibilityBroker
SetNow(now time.Time)
CreateQueue(name string) error
Send(queue, body string) (string, error)
Receive(queue string, max int, visibility time.Duration) ([]Receipt, error)
ExtendVisibility(queue, handle string, d time.Duration) (time.Time, error)
ChangeVisibility(queue, handle string, at time.Time) error
Delete(queue, handle string) error
Message(queue, id string) (Message, bool)
InFlight(queue string) ([]InFlight, error)
DeadLetters(queue string) ([]DeadLetter, error)
RedeliverDeadLetter(queue, messageID string) error
Purge(queue string) (int, error)
Stats(queue string) (QueueStats, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 队列名为空白时建队返回 ErrInvalidQueue；重复建队返回 ErrQueueExists；向不存在的队列发送返回 ErrQueueNotFound；消息体为空白返回 ErrEmptyBody，被拒绝的发送不占容量。
2. 单队列消息数达到上限后发送返回 ErrLimitExceeded 并保留现有消息；消息数按可见、在途与延迟可见合计，死信单独计数。
3. Receive 只领取可见时刻不晚于当前时间的消息，按入队先后返回；单次数量受配置批量上限约束，请求值超过上限按上限发放。
4. 同一消息同一时间最多一个有效租约；接收返回的句柄与本次投递绑定，领取时投递计数加一，租约到期后消息重新可见并再次计一次投递。
5. 用不属于当前有效租约的句柄删除或延期必须被拒绝并返回 ErrUnknownHandle；租约已过期的句柄同样无效，消息仍可被其他消费者接收。
6. 删除成功后消息立即消失，之后不得再被接收、延期或查询到；删除与租约到期并发时以先发生的状态为准。
7. 延长可见性只能延长当前租约，新到期时刻从当前时间起算且不得超过队列允许的最大可见时长；超过上限的请求整单拒绝并返回 ErrInvalidVisibility，租约剩余时间保持不变。
8. 主动改可见性到未来时刻进入延迟可见，期间不参与接收，到点后重新可见；改到过去或当前时刻视为立即重新可见，并消耗一次投递计数。
9. 租约到期且投递计数达到最大投递次数的消息转入死信，不再参与普通接收；死信记录保留消息体、投递次数与转入时间，转回普通队列必须显式发起。
10. 单队列在途数、死信数与单次接收批量都有上限，达到在途上限时新的领取整批拒绝并保留现有租约，不能挤掉已经在途的消息。
11. 清理队列删除全部可见与延迟可见消息并返回条数，在途消息的租约不受影响；死信不参与普通清理。
12. 快照包含队列、消息、租约、投递计数与死信；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态，恢复后已删除消息不得复活，在途租约按剩余时间继续有效。

硬性约束：接收、延期、删除与到期结算在队列级临界区完成，并发领取同一消息只能产生一个有效租约，容量与计数不得超卖；快照必须原子读取，恢复要么全成要么全不成，重启后已删除消息与死信不得丢失或复活；单队列消息数、在途数、死信数与单次接收批量都是硬上限：消息满时拒绝发送，在途满时整批拒绝领取，死信满时淘汰最旧记录，批量按上限裁剪。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发领取、租约到期与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
cd batch53-go-infra-cloud-05
go test ./...
```
