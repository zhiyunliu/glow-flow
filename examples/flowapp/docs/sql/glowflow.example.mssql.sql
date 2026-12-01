-- 样例数据库初始化(SQL Server)，可重复执行
IF DB_ID(N'glowflow_example') IS NULL
	CREATE DATABASE glowflow_example;
GO

USE glowflow_example;
GO

-- order_create 流程 xdb 节点写入的订单
IF OBJECT_ID(N'dbo.example_order', N'U') IS NULL
	CREATE TABLE dbo.example_order (
		id           BIGINT IDENTITY(1, 1) NOT NULL PRIMARY KEY,
		order_no     NVARCHAR(64)   NOT NULL,
		user_id      NVARCHAR(64)   NOT NULL,
		amount       DECIMAL(18, 2) NOT NULL,
		pay_amount   DECIMAL(18, 2) NOT NULL,
		total_qty    INT            NOT NULL,
		risk_level   NVARCHAR(16)   NULL,
		member_level NVARCHAR(16)   NULL,
		[status]     NVARCHAR(16)   NOT NULL,
		create_time  DATETIME       NOT NULL DEFAULT GETDATE()
	);
GO

-- device_alarm 流程 xdb 节点写入的告警记录
IF OBJECT_ID(N'dbo.example_alarm_log', N'U') IS NULL
	CREATE TABLE dbo.example_alarm_log (
		id          BIGINT IDENTITY(1, 1) NOT NULL PRIMARY KEY,
		device_id   NVARCHAR(64)   NOT NULL,
		alarm_level NVARCHAR(16)   NOT NULL,
		alarm_count INT            NOT NULL,
		content     NVARCHAR(1000) NOT NULL,
		create_time DATETIME       NOT NULL DEFAULT GETDATE()
	);
GO

-- 引擎执行状态(glow-flow contrib/statestorage/xdb)：流程实例状态
IF OBJECT_ID(N'dbo.flow_instance_state', N'U') IS NULL
	CREATE TABLE dbo.flow_instance_state (
		instance_id varchar(64)   NOT NULL,
		chain_id    varchar(32)   NOT NULL,
		[version]   varchar(32)   NOT NULL,
		[status]    varchar(16)   NOT NULL,
		state_data  nvarchar(max) NOT NULL,
		create_time datetime      NOT NULL DEFAULT GETDATE(),
		update_time datetime      NOT NULL DEFAULT GETDATE(),
		CONSTRAINT PK_flow_instance_state PRIMARY KEY CLUSTERED (instance_id)
	);
GO

-- 引擎执行状态：节点执行记录，每次节点执行一条
IF OBJECT_ID(N'dbo.flow_node_state', N'U') IS NULL
	CREATE TABLE dbo.flow_node_state (
		instance_id varchar(64)   NOT NULL,
		seq         bigint        NOT NULL,
		node_id     varchar(64)   NOT NULL,
		chain_id    varchar(32)   NOT NULL,
		[version]   varchar(32)   NOT NULL,
		[status]    varchar(16)   NOT NULL,
		attempts    int           NOT NULL DEFAULT 0,
		state_data  nvarchar(max) NOT NULL,
		create_time datetime      NOT NULL DEFAULT GETDATE(),
		update_time datetime      NOT NULL DEFAULT GETDATE(),
		CONSTRAINT PK_flow_node_state PRIMARY KEY CLUSTERED (instance_id, seq)
	);
GO
