# batch53-go-safety-auth-02 / ticket_cache_warden

模块路径：`gsb/batch53-go-safety-auth-02`
包名：`task`
实现文件：`ticket_cache_warden.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth-02` 导入实现）

## 题面

值班室接到三类工单：一台应用服务器上多个主体共用同一个缓存，甲用户取票时拿到了乙用户的服务票据；另一台机器上刚续期成功的票据在分钟级清理后消失，用户被迫重新认证；还有票据到期后取票接口返回空票据和空错误，调用方把空值当成有效票据继续使用。复盘发现创建、存入、取票、续期与清理各自为政，未按主体与缓存隔离，也未把标志和寿命纳入判定。逻辑落在模块 gsb/batch53-go-safety-auth-02 的 ticket_cache_warden.go，包名 task，类型 TicketCacheWarden，测试经 gsb/batch53-go-safety-auth-02 导入。

关键方法签名保持如下：

NewTicketCacheWarden(cfg CacheConfig) *TicketCacheWarden
Config() CacheConfig
SetNow(now time.Time)
CreateCache(cacheID, principal string) error
DestroyCache(cacheID string) error
CacheInfo(cacheID string) (CacheInfo, bool)
StoreTicket(cacheID string, ticket Ticket) error
GetTicket(cacheID string, req TicketRequest) (Ticket, error)
RenewTicket(cacheID, ticketID string) (Ticket, error)
RemoveTicket(cacheID, ticketID string) error
PurgeExpired(cacheID string, limit int) (int, error)
Lifetime(cacheID, ticketID string) (time.Duration, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 创建缓存校验缓存标识与主体非空，同一标识重复创建拒绝，缓存总数有上限；销毁缓存同时清掉其全部票据，未知缓存明确报错。
2. 存入票据校验标识、类型与有效期；主体票据不得带服务名，服务票据必须有服务名；签发晚于到期或票据已到期时拒绝。
3. 票据主体与缓存主体不一致、或票据声明的缓存标识与目标缓存不一致时拒绝；空主体与空缓存标识按目标缓存绑定。
4. 票据标识在缓存内唯一，同一标识出现在不同缓存中互不影响；单缓存票据数有硬上限，超限存入不得挤掉已有票据。
5. 取票只返回服务票据，主体票据不能当服务票据使用；没有匹配服务返回未找到；只有过期票据或取票返回瞬间到期时，都要给出明确过期结论，不得用空票据冒充成功。
6. 取票按请求核对可转发与可代理标志，缺少所需标志的票据不能返回；同服务多张可用票据按最早到期优先。
7. 续期只在到期前的续期窗口内进行，非可续期票据拒绝；续期把到期时间设为当前时刻加一个续期租期，但不得超过票据自签发起允许的最大寿命，触顶拒绝。
8. 过期票据不得再被取出或续期；清理按到期时间升序批量删除，单次数量不得超过配置批量，非正数或超批量明确报错。
9. 查询剩余寿命按当前时刻计算；主体票据与服务票据共享单缓存条目上限，但分别保留类型与服务名。
10. 同一主机的多个缓存必须完全隔离，取票、续期、清理与寿命查询只能作用于指定缓存，不得跨缓存命中同名票据。
11. 续期与清理并发时，刚续期的票据不得被当作过期项删除；快照要保留缓存、票据、标志与有效期，恢复后取票与寿命查询保持一致，载荷损坏或超限不得破坏现有缓存。

硬性约束：并发与原子性方面，创建、销毁、存入、取票、续期、清理与寿命查询必须在同一临界区完成，并发取票与清理不得读到半更新状态，同一票据的续期与清理要有确定先后。快照与重启方面，导出不得看到半更新缓存，恢复要么全成要么全不成，重启后票据标志、有效期与剩余寿命不得失真。资源上限方面，缓存数、单缓存票据数、清理批量与快照大小都是硬上限，不能靠无限追加或忽略批量限制绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发取票、清理与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```
