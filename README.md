# batch53-go-safety-auth-04 / token_exchange_arbiter

模块路径：`gsb/batch53-go-safety-auth-04`
包名：`task`
实现文件：`token_exchange_arbiter.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth-04` 导入实现）

## 题面

对外网关上线令牌交换后，客服系统换到的派生令牌居然带着比原令牌更宽的范围；另一个参与方用只允许签发的令牌冒充主体令牌，也换出了可用凭证；撤销某个祖先令牌后，仍有一批后代在有效期内继续访问。审计还发现交换链越接越深，单链节点数没有上限，同一祖先被撤销两次时第二次又把后代扫了一遍并重复计数。逻辑落在模块 gsb/batch53-go-safety-auth-04 的 token_exchange_arbiter.go，包名 task，类型 TokenExchangeArbiter，测试经 gsb/batch53-go-safety-auth-04 导入。

关键方法签名保持如下：

NewTokenExchangeArbiter(cfg ExchangeConfig) *TokenExchangeArbiter
Config() ExchangeConfig
SetNow(now time.Time)
RegisterType(name string, policy TypePolicy) error
Types() []string
Submit(req ExchangeRequest) (DerivedToken, error)
Derived(id string) (DerivedToken, bool)
Descendants(id string) []DerivedToken
Revoke(id string) (int, error)
PurgeExpired(limit int) (int, error)
CountBySubject(subject string) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 登记类型时名称非空、至少允许主体或参与方之一，重复类型拒绝，类型总数有上限，类型列表按名称升序。
2. 交换请求校验两个令牌的标识、类型、主体、受众、范围与时间；主体令牌与参与方令牌标识相同拒绝，空字段拒绝。
3. 两个令牌都必须在有效期内且签发时间不晚于当前；过期与尚未生效分别给出明确结论。
4. 主体令牌类型必须允许主体角色，参与方令牌类型必须允许参与方角色；参与方令牌不能当主体令牌使用，反之亦然。
5. 派生主体绑定主体令牌的主体，参与方主体单独记录；两者主体相同拒绝。
6. 请求受众必须同时出现在两个令牌的受众集合中，派生受众只能收窄不能新增。
7. 请求范围必须同时属于两个令牌的范围交集；未请求范围时按主体令牌范围处理，但不得超过参与方令牌允许的范围。
8. 派生到期时间取两个输入令牌中较早者，且不得超过配置的派生寿命上限；范围去重后按名称升序。
9. 派生深度从一计起，主体令牌本身是派生令牌时深度加一并记录父与根；超过深度上限拒绝。
10. 单链节点数、每主体派生数与快照规模有硬上限；单链节点数把最初提交的令牌也算作一个节点。
11. 按祖先撤销要级联到全部后代并返回被撤销令牌总数（含祖先），后代查询按深度与标识升序；同一祖先第二次撤销返回已撤销，不得重复级联。
12. 过期派生按到期时间升序批量清理，清理数量必须为正；快照保留类型、派生关系、撤销标记与计数，恢复后级联撤销关系一致，载荷损坏或超限不得破坏现有状态。

硬性约束：并发与原子性方面，类型登记、交换、撤销与清理必须在同一临界区完成，并发交换不得产生环或让后代挂到尚未写入的父节点上，级联撤销期间不得出现部分后代已撤销、部分仍可用的中间视图。快照与重启方面，导出不得看到半更新的派生图，恢复要么全成要么全不成，重启后父链、根标识、深度与撤销标记不得失真。资源上限方面，类型数、派生深度、单链节点数、每主体派生数与快照大小都是硬上限，不能靠重复交换或无限接链绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发交换、级联撤销与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
