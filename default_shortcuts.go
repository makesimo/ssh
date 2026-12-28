package gateway

type defaultAIShortcut struct {
	name     string
	category string
	prompt   string
}

const legacyUpdateDashboardPrompt = "请先读取当前机器看板，结合已知或只读核实的最新服务器状态（系统与资源水位、服务与监听端口、存储挂载、容器与环境、关键路径与安全配置、异常告警），用 Tabs 按分类与数量原地更新状态看板（只记当前状态，不记排查过程）。"

var defaultAIShortcuts = []defaultAIShortcut{
	{
		name:     "更新看板",
		category: "看板",
		prompt:   "请先读取当前机器看板，结合已知或只读核实的最新服务器状态（系统与资源水位、服务与监听端口、存储挂载、容器与环境、关键路径与安全配置、异常告警），用 Tabs 按分类与数量原地更新状态看板（只记当前状态，不记排查过程）。本次只需要更新看板，回复尽量简短（一句话说明结果即可，不要在对话中重复输出看板详情）。",
	},
	{
		name:     "安全体检",
		category: "安全",
		prompt:   "对当前机器做一次只读安全巡检：检查 SSH 登录策略、~/.ssh 与 authorized_keys 权限、非回环监听端口、待处理安全更新与异常进程，按风险高低给出结论和建议。",
	},
	{
		name:     "漏洞研判",
		category: "安全",
		prompt:   "检查当前机器的系统发行版、已安装关键软件包与运行中服务，结合实际监听暴露面判断是否存在高风险安全漏洞，区分是否受影响并给出处理优先级（注意发行版 Backport 补丁）。",
	},
	{
		name:     "SSH 安全",
		category: "安全",
		prompt:   "只读检查当前机器的 sshd 生效配置、~/.ssh 与 authorized_keys 属主及权限，以及最近的认证失败日志，评估风险并给出最小改动修复建议。",
	},
	{
		name:     "性能排障",
		category: "排障",
		prompt:   "排查当前机器的 CPU、内存、负载和磁盘 I/O，找出资源占用最高的进程与服务，分析可能原因并给出处理建议。",
	},
	{
		name:     "日志分析",
		category: "排障",
		prompt:   "查看当前机器最近的系统错误日志与异常 systemd 服务，归纳关键报错并定位根因。",
	},
	{
		name:     "磁盘检查",
		category: "运维",
		prompt:   "检查当前机器各挂载点磁盘空间与 inode 使用率，定位占用最大的目录或日志文件，给出安全清理建议（不要直接删除文件）。",
	},
}

// seedDefaultShortcuts installs editable global commands and AI prompts once per data directory.
func (s *Store) seedDefaultShortcuts() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("INSERT INTO settings(name,value) VALUES('default_shortcuts_v1','1') ON CONFLICT(name) DO NOTHING")
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		for _, command := range []string{"pwd", "ls -lah", "df -h", "free -h", "uptime"} {
			_, err = tx.Exec("INSERT INTO shortcuts(id,name,command,target_id,kind,category) SELECT lower(hex(randomblob(16))),?,?,'*','command','' WHERE NOT EXISTS (SELECT 1 FROM shortcuts WHERE command=? AND target_id='*')", command, command, command)
			if err != nil {
				return err
			}
		}
	}

	aiRes, err := tx.Exec("INSERT INTO settings(name,value) VALUES('default_ai_shortcuts_v1','1') ON CONFLICT(name) DO NOTHING")
	if err != nil {
		return err
	}
	if n, err := aiRes.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		for _, item := range defaultAIShortcuts {
			_, err = tx.Exec(
				"INSERT INTO shortcuts(id,name,command,target_id,kind,category) SELECT lower(hex(randomblob(16))),?,?,'*','ai_prompt',? WHERE NOT EXISTS (SELECT 1 FROM shortcuts WHERE name=? AND target_id='*' AND kind='ai_prompt')",
				item.name, item.prompt, item.category, item.name,
			)
			if err != nil {
				return err
			}
		}
	}

	aiNoteRes, err := tx.Exec("INSERT INTO settings(name,value) VALUES('default_ai_shortcuts_v2','1') ON CONFLICT(name) DO NOTHING")
	if err != nil {
		return err
	}
	if n, err := aiNoteRes.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		noteItem := defaultAIShortcuts[0]
		_, err = tx.Exec(
			"INSERT INTO shortcuts(id,name,command,target_id,kind,category) SELECT lower(hex(randomblob(16))),?,?,'*','ai_prompt',? WHERE NOT EXISTS (SELECT 1 FROM shortcuts WHERE name IN (?,'写笔记') AND target_id='*' AND kind='ai_prompt')",
			noteItem.name, noteItem.prompt, noteItem.category, noteItem.name,
		)
		if err != nil {
			return err
		}
	}

	aiDashRes, err := tx.Exec("INSERT INTO settings(name,value) VALUES('default_ai_shortcuts_v3','1') ON CONFLICT(name) DO NOTHING")
	if err != nil {
		return err
	}
	if n, err := aiDashRes.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		dashItem := defaultAIShortcuts[0]
		_, err = tx.Exec(
			"UPDATE shortcuts SET name=?, command=?, category=? WHERE name='写笔记' AND command='把上面内容整理后与原笔记合并' AND target_id='*' AND kind='ai_prompt'",
			dashItem.name, dashItem.prompt, dashItem.category,
		)
		if err != nil {
			return err
		}
	}
	aiDashBriefRes, err := tx.Exec("INSERT INTO settings(name,value) VALUES('default_ai_shortcuts_v4','1') ON CONFLICT(name) DO NOTHING")
	if err != nil {
		return err
	}
	if n, err := aiDashBriefRes.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		dashItem := defaultAIShortcuts[0]
		_, err = tx.Exec(
			"UPDATE shortcuts SET command=? WHERE name='更新看板' AND command=? AND target_id='*' AND kind='ai_prompt'",
			dashItem.prompt, legacyUpdateDashboardPrompt,
		)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
