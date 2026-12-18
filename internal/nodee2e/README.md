# 贴近生产环境的混合 Create 基准测试

在一台可随时丢弃的 Linux 主机上，分别构建 main 版本和候选版本的面板二进制文件，并让两者使用同一个锁定版本的 Xray 二进制文件。设置 `XUI_NODE_E2E_PRE_UPGRADE_BINARY`、`XUI_NODE_E2E_BINARY`、`XUI_NODE_E2E_XRAY_BINARY` 和 `XUI_NODE_E2E_POSTGRES_DSN`。使用 PostgreSQL 18，以及一个能够创建和删除 fixture 数据库的角色。

把 `XUI_NODE_E2E_RECEIVER_CGROUP_ROOT` 设为一个已委派的 cgroup v2 目录，其中包含可写的 `receiver-1`、`receiver-2` 和 `receiver-3` 子组。在每个子组中配置有限的 `cpu.max` 和 `memory.max`。第二个接收端拥有十个入站，可以给它更低的 CPU 配额来模拟慢速对端。测试框架在启动 Xray 之前把每个接收端放进分配给它的组，并在两个版本之间复用相同的限制。

```sh
go test -tags node_load_bench ./internal/nodee2e -run '^TestPairedProductionMixedCreate$' -count=1 -timeout 90m -v
```

测试框架按 main/候选 和 候选/main 的顺序成对运行。每个 fixture 有 23 个 VLESS 入站，按 11+1+10+1 分布，共 106,076 个成员关系，初始设置约 89 MB。它报告冷、热两个阶段的 CRUD 请求百分位数，分别包括和不包括一次被阻塞的接收端删除。四个 worker 针对同一批入站发起请求，同时每个面板按固定节奏转发 12 个实时 VLESS 载荷。每个阶段都会检查中间状态下持久化的成员关系和实时凭据、最终的删除结果，以及主面板和各接收端基线中的累计流量。被阻塞的阶段还会检查墓碑记录在主面板重启后依然存在，并在接收端解除阻塞后被清除。
