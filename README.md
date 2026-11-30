# batch53-go-safety-sys-04

## 题面

合规扫描发现同一份被篡改的二进制仍被判为通过，度量日志中间断了一条也没人发现，评估密钥轮换后旧日志全部验不过。请在模块 gsb/batch53-go-safety-sys-04 的 ima_policy_warden.go 里修好 ImaPolicyWarden，维护策略规则、追加日志与评估结论。

需要保持的公开入口：NewImaPolicyWarden(ImaConfig) *ImaPolicyWarden；LoadRules([]Rule) error；MatchRule(path string, owner int) (MatchResult, error)；RegisterKey(keyID string) error；RotateKey(keyID string) error；RevokeKey(keyID string) error；RecordMeasurement(path, digest string, owner int) (LogEntry, error)；AppendLog(LogEntry) (LogEntry, error)；Evaluate(path string, owner int, digest string) (Appraisal, error)；VerifyLog() error；LogEntries() []LogEntry；Snapshot() ([]byte, error)；Restore([]byte) error。ImaConfig 的规则数、日志条数、单条字节数和快照字节上限都要生效。

需要修好的行为：
1. 加载策略要校验规则数、规则标识非空且唯一、动作只能是度量或不度量、优先级在零到一百之间、路径前缀绝对、属主为负一或非负；任一条不合法则整次拒绝，旧策略保持不变。
2. 匹配时属主负一表示任意属主，否则必须精确相等；路径前缀只按路径段命中，前缀 /usr/bin 不能命中 /usr/binx；没有命中时按不度量处理并给出默认依据。
3. 多条规则命中时优先级高者胜出，优先级相同则先加载者胜出；命中结果要带规则标识、动作、优先级和依据。
4. 同一文件同时命中度量与不度量规则时，以优先级更高者为准，并在命中结果里留下是哪条规则定的依据。
5. 命中不度量规则时记录度量返回 ErrNotMeasured，日志不得增加。
6. 日志序号从一开始严格加一，首条前序摘要为空，之后每条的前序摘要必须等于上一条摘要；每条记录要写下当时的密钥标识；条数达到上限返回 ErrLogFull。
7. 外部追加日志要校验序号与前序摘要，序号不符返回 ErrLogSequence，前序摘要不符返回 ErrLogChainBroken；路径、摘要格式和单条大小不合法分别报错。
8. 密钥标识不能为空且不可重复，轮换到未登记密钥返回 ErrKeyNotFound；轮换只影响之后的记录，历史记录仍保留写入时的密钥标识。
9. 校验日志要检查序号连续与摘要链，评估返回通过、失败或跳过，通过的评估要带命中的日志序号；快照与恢复要保留规则、日志、密钥与当前密钥，坏数据返回 ErrBadSnapshot，超限返回 ErrSnapshotTooLarge。
10. 密钥被撤销后，新评估要拒绝并返回 ErrKeyRevoked，但历史日志仍然可以校验通过。

硬性约束：日志只能追加，度量与轮换并发时不能产生断号或断链，读取方要么看到完整旧尾部，要么看到完整新条目；恢复后的日志必须能从第一条连续校验到最后一条。验收以 go test ./... 的十五条用例全部通过为准，不得改动用例、不得跳过、不得按固定输入写死返回值；并发度量与密钥轮换要自行构造场景验证；只做本地实现，交付源码、跑测记录和简短说明。

## 运行方式

在任务包根目录执行：

    go test ./...

模块路径：gsb/batch53-go-safety-sys-04
根包名：task
测试包：task（tests 目录，导入路径 gsb/batch53-go-safety-sys-04）
实现文件：ima_policy_warden.go
