package api

import (
	"github.com/gin-gonic/gin"
	"github.com/xiaobei/singbox-manager/internal/storage"
)

func removedNodesForOps(base *storage.AppData, ops []agentOp) []storage.Node {
	var removed []storage.Node
	for _, op := range ops {
		if op.Action != "delete" {
			continue
		}
		switch op.Resource {
		case "manual_node":
			for _, n := range base.ManualNodes {
				if n.ID == op.ID {
					removed = append(removed, n.Node)
				}
			}
		case "subscription":
			for _, sub := range base.Subscriptions {
				if sub.ID != op.ID {
					continue
				}
				for _, node := range sub.Nodes {
					node.SubscriptionID = sub.ID
					removed = append(removed, node)
				}
			}
		}
	}
	return removed
}

// GUI 和变更集都在所有编辑完成后的快照上检查删除，允许同一事务先解除引用。
// baseDataForOps 只校验数据修改后的基础配置；buildDataForOps 用于实际应用的候选配置，包含已发布补丁。
func (s *Server) baseDataForOps(base, candidate *storage.AppData, ops []agentOp, preview bool) (string, error) {
	return s.dataBuilder(candidate, preview).WithRemovedNodes(removedNodesForOps(base, ops)).BuildJSON()
}

func (s *Server) buildDataForOps(base, candidate *storage.AppData, ops []agentOp, preview bool) (string, error) {
	raw, _, err := renderConfig(s.dataBuilder(candidate, preview).WithRemovedNodes(removedNodesForOps(base, ops)), candidate.Settings, candidate.PatchState().Published)
	return raw, err
}

func (s *Server) deleteNodeSource(c *gin.Context, resource string) {
	base := s.store.Snapshot()
	candidate := deepCopy(base)
	op := agentOp{Resource: resource, Action: "delete", ID: c.Param("id")}
	if err := applyOp(candidate, &op, s.opEnv(candidate)); err != nil {
		c.JSON(404, gin.H{"error": err.Error()})
		return
	}
	raw, err := s.baseDataForOps(base, candidate, []agentOp{op}, true)
	if err != nil {
		c.JSON(400, gin.H{"error": "无法删除，请先检查引用：" + err.Error()})
		return
	}
	if _, err := s.processManager.Version(); err == nil {
		if err := s.processManager.CheckConfig([]byte(raw)); err != nil {
			c.JSON(400, gin.H{"error": "内核校验失败，未删除：" + err.Error()})
			return
		}
	}
	if err := s.store.Replace(candidate); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	if err := s.autoApplyConfig(); err != nil {
		c.JSON(200, gin.H{"warning": "删除成功，但自动应用配置失败: " + err.Error()})
		return
	}
	c.JSON(200, gin.H{"message": "删除成功"})
}
