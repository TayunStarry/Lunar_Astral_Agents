package clock

import "time"

// MaintenanceSchedules 是基础设施类的固定间隔维护任务。
//
// 业务时钟（心跳/意图/情绪回落/群 GC）由各自能力注册，不在这里；
// 这里只放"没人触发也会到点、但不改变她说什么"的系统健康任务。
func MaintenanceSchedules() []Schedule {
	return []Schedule{
		{
			ID:     "plugin.reconcile",
			Scope:  "plugin",
			Class:  Maintenance,
			Every:  time.Minute,
			Reason: "plugin_reconcile",
		},
	}
}
