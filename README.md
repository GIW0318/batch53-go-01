# batch53-go-safety-net2-03 / oblivious_relay_guard

模块路径：`gsb/batch53-go-safety-net2-03`
包名：`task`
实现文件：`oblivious_relay_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-net2-03` 导入实现）

## 题面

运维在周三凌晨发现匿名中继的请求量突然翻倍，抓包后确认同一份封装被两个中继进程各解了一次，内层请求被重复转发；另有一批客户端在密钥轮换后继续使用旧封装，全部被判失效，而同一网关的另一批旧封装却被接受，边界完全对不上；还有一次内层请求自己声明了目标地址，中继照着转发到了没有授权的网关。问题落点在模块 gsb/batch53-go-safety-net2-03 的 oblivious_relay_guard.go，包名为 task，类型 ObliviousRelayGuard。该类型按目标网关的密钥配置识别封装格式，解出内层请求，校验完整性与新鲜度，按配置目标转发并把响应重新封装，同时保证中继不接触内层身份。

关键方法保持如下签名：
NewObliviousRelayGuard(limits Limits) *ObliviousRelayGuard
SetNow(now time.Time)
LoadConfig(configs []KeyConfig) (int, error)
Rotate(gateway string, cfg KeyConfig) error
CurrentConfig(gateway string) (KeyConfig, bool)
Unseal(enc Encapsulation) (UnsealOutcome, error)
Forward(requestID string) (ForwardOutcome, error)
WrapResponse(requestID string, payload []byte) (ResponseEnvelope, error)
InFlight(target string) int
Request(requestID string) (RequestInfo, bool)
Stats() RelayStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1、密钥配置的网关、密钥编号、目标地址、完整性标签任一为空，或代数小于一、有效期起止颠倒时，载入整批拒绝并返回 ErrInvalidConfig，不得留下半批配置。
2、同一网关的配置代数受硬上限约束，超过返回 ErrCapacity；载入失败后当前配置保持原样，不能出现只写了一半的代际。
3、当前配置取同一网关代数最高的一份，旧代际仍可按密钥编号查到；未知网关返回 ErrUnknownGateway，网关存在但密钥编号未知返回 ErrUnknownKey。
4、封装必须带网关、密钥编号、随机数、载荷与完整性标签，完整性标签与配置不符返回 ErrIntegrity，载荷为空返回 ErrInvalidRequest。
5、封装的新鲜度按封装创建时间与配置有效期双重判定，任一时间落在有效期外返回 ErrStale，过期封装不得写入重放标记。
6、同一网关、同一密钥编号、同一随机数在有效期内只能被接受一次，重复解封返回 ErrReplayed 并累加重放计数；解封与重放标记写入必须原子完成。
7、目标地址只能来自命中的密钥配置，内层声明与配置目标不一致时返回 ErrTargetMismatch 并记入审计归属，不能按内层声明转发。
8、每个目标地址的在途请求数受硬上限约束，超限返回 ErrCapacity 且不消耗随机数；已解封请求保持可查询，响应完成后名额释放。
9、请求必须按先解封、再转发、最后封装响应的顺序推进；未解封就转发返回 ErrUnknownRequest，重复转发返回 ErrAlreadyForwarded，未转发就封装响应返回 ErrNotForwarded，空响应返回 ErrInvalidRequest。
10、密钥轮换只能新增更高代数，代数不递增返回 ErrInvalidConfig；轮换后旧配置在重叠期内仍可解封，但新请求只能使用当前代际，旧代际不得再签发新封装。
11、快照要保存全部配置代际、重放标记、请求状态与在途计数，恢复后同一封装仍然判重、当前代际与请求状态一致；载荷损坏返回 ErrBadSnapshot 且不破坏现有状态。
12、同一目标上的并发解封、转发与响应封装必须按请求隔离，不能把一条请求的响应封到另一条请求上。

硬性约束：解封、重放标记写入与在途计数必须在同一临界区内完成，并发解封同一随机数不得出现两个成功；快照必须原子读取，恢复要么全成要么全不成，重启后重放标记与配置代际不得丢失；每目标在途数、配置代际数与载荷长度都是硬边界，不能靠追加记录绕过。

验收：在包目录执行 go test ./...，仓库自带的十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发解封、密钥轮换与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
