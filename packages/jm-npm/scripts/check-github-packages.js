#!/usr/bin/env node
"use strict"

// 发布后以拥有读取权限的维护者身份核对。不会改变包的可见性。
const { execFileSync } = require("node:child_process")
const { tools } = require("./build-npm-packages.js")
const repo = "wcpe/JianManager"
const inventory = [
  ...Object.entries(tools).flatMap(([tool, { platforms }]) =>
    [tool, ...platforms.map(id => tool + "-" + id)].map(name => ["npm", name])),
  ...["control-plane", "worker", "jm"].map(role => ["container", "jianmanager-" + role]),
]

function read(route) {
  return JSON.parse(execFileSync("gh", ["api", "--method", "GET", route], {
    stdio: ["ignore", "pipe", "ignore"], encoding: "utf8",
  }))
}

function checkGithubPackages(version, get = read) {
  if (!/^\d+\.\d+\.\d+$/.test(version)) throw Error("需指定 X.Y.Z 正式版本")
  const failures = []
  for (const [kind, name] of inventory) {
    const route = "users/wcpe/packages/" + kind + "/" + name
    try {
      const pkg = get(route)
      if (pkg.repository?.full_name !== repo) failures.push(name + " 未关联当前仓库")
      if (pkg.visibility !== "public") failures.push(name + " 仍未公开")
      const versions = get(route + "/versions?per_page=100")
      if (kind === "npm") {
        if (!versions.some(v => v.name === version)) failures.push(name + " 缺少目标版本")
      } else if (!versions.some(v => [version, "v" + version, "latest"].every(tag => v.metadata?.container?.tags?.includes(tag)))) {
        failures.push(name + " 的三个发行标签未指向同一镜像索引")
      }
    } catch {
      failures.push(name + " 读取失败，请核对包是否存在和当前账户权限")
    }
  }
  return failures
}

if (require.main === module) {
  const failures = checkGithubPackages(process.argv[2] || "")
  for (const failure of failures) console.error(failure)
  if (failures.length) process.exitCode = 1
  else console.log("已核对 9 个 npm 包及 3 个容器包的版本、仓库和公开状态")
}
module.exports = { checkGithubPackages }
