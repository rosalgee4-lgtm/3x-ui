# 审计按节点的客户端流量基线

请通过只读连接对主面板数据库运行下面的查询。它同时适用于 SQLite 和 PostgreSQL，按已配置的节点 ID 报告计数，且不会返回邮箱地址。每一行都恰好落入各分类的某一种组合。

```sql
WITH baseline_class AS (
    SELECT t.node_id,
           CASE
               WHEN n.id IS NULL THEN 'missing node'
               WHEN n.enable THEN 'enabled node'
               ELSE 'disabled node'
           END AS peer_state,
           CASE
               WHEN c.id IS NULL THEN 'missing client'
               WHEN EXISTS (
                   SELECT 1 FROM client_inbounds ci
                   JOIN inbounds i ON i.id = ci.inbound_id
                   WHERE ci.client_id = c.id AND i.node_id = t.node_id
               ) THEN 'attached to this node'
               WHEN EXISTS (
                   SELECT 1 FROM client_inbounds ci
                   WHERE ci.client_id = c.id
               ) THEN 'has other or dangling links'
               WHEN c.sync_orphaned_at > 0 THEN 'sync orphan marked'
               ELSE 'unattached client'
           END AS ownership,
           CASE WHEN ct.id IS NULL THEN 0 ELSE 1 END AS has_local_traffic,
           CASE WHEN EXISTS (
               SELECT 1 FROM node_pending_resets r
               WHERE r.node_id = t.node_id AND r.email = t.email
           ) OR EXISTS (
               SELECT 1 FROM node_pending_client_deletes d
               WHERE d.node_id = t.node_id AND d.email = t.email
           ) OR EXISTS (
               SELECT 1 FROM node_pending_depletions d
               WHERE d.node_id = t.node_id AND d.email = t.email
           ) THEN 1 ELSE 0 END AS pending_delivery,
           CASE WHEN t.dipped_while_frozen THEN 1 ELSE 0 END AS frozen_dip
    FROM node_client_traffics t
    LEFT JOIN nodes n ON n.id = t.node_id
    LEFT JOIN clients c ON c.email = t.email
    LEFT JOIN client_traffics ct ON ct.email = t.email
)
SELECT node_id, peer_state, ownership, has_local_traffic, pending_delivery,
       frozen_dip, COUNT(*) AS baselines
FROM baseline_class
GROUP BY node_id, peer_state, ownership, has_local_traffic, pending_delivery, frozen_dip
ORDER BY node_id, peer_state, ownership, has_local_traffic, pending_delivery, frozen_dip;
```

基线表缺少记录存续时间（age）和客户端实例代次（incarnation）的字段。客户端或成员关系查询结果为空，并不能确定该记录的删除来源。审查候选记录时，请把节点可达性、保留的流量、正在进行的迁移，以及尚未完成的重置/删除/耗尽任务都考虑进去。冻结期间计数器的回落可以作为续期的证据。如果某条基线已经关联到一个被重新创建的邮箱，它可能与正常使用无法区分。

请保留状态不明的行以供审计。对已审查行进行任何可选的清理，都需要有该记录已退役的正面证据、一个会重新检查归属和数据库代次（generation）的有界事务，以及已提交变更的计数。在考虑处理生产数据之前，请先用一份一次性副本验证该策略。
