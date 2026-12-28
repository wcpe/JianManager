import React from 'react'
import Layout from '@theme/Layout'
import Link from '@docusaurus/Link'
import styles from './index.module.css'

const chapters = [
  ['wiki/pages', '管理台页面索引', '按菜单或地址查每个页面的用法和操作权限。'],
  ['wiki/installation', '安装与验收', '选择安装方式，检查持久化、节点和游戏连接。'],
  ['wiki/nodes', '节点与运行时', '接入主机，登记 JDK，准备核心、探针和模板。'],
  ['INSTANCES', '创建与接管实例', '搭建 Paper 和 Velocity，或导入已有目录。'],
  ['wiki/console', '实例控制台', '管理终端、插件、配置文件和回收站。'],
  ['DEPLOY', '部署与配置', '选择部署方式，配置节点、端口和运行时。'],
  ['OPERATIONS', '日常运维与排障', '准备备份和回滚，定位节点与实例故障。'],
  ['LOGS', '日志与审计', '检索游戏服输出，核对进程和平台操作。'],
]

export default function Home() {
  return (
    <Layout title="使用手册" description="从第一台 Worker 接入到 Minecraft 群组服的部署、运行与维护。">
      <main className={styles.main}>
        <section className={styles.hero}>
          <div>
            <p className={styles.kicker}>JianManager / 使用手册</p>
            <h1>在一个面板管理多台游戏服</h1>
            <p>从接入第一台节点到搭建 Minecraft 群组服，集中管理实例、终端和日志。Worker 主动连接面板，家用网络和云主机都能接入。</p>
            <div className={styles.actions}>
              <Link className="button button--primary button--lg" to="/docs/QUICKSTART">快速开始 →</Link>
              <Link className="button button--outline button--primary button--lg"
                href="https://github.com/wcpe/JianManager/releases/latest">下载面板</Link>
            </div>
          </div>
          <img className={styles.preview} src={require('../../../docs/screenshots/dashboard.jpg').default}
            alt="JianManager 面板中的节点状态和资源用量总览，使用模拟数据" />
        </section>
        <section aria-label="按任务查阅" className={styles.chapters}>
          {chapters.map(([id, title, text]) => (
            <Link className={styles.chapter} to={'/docs/' + id} key={id}>
              <h2>{title} <span aria-hidden="true">↗</span></h2>
              <p>{text}</p>
            </Link>
          ))}
        </section>
      </main>
    </Layout>
  )
}
