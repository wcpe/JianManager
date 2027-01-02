#!/usr/bin/env node
"use strict"

// 只生成独立候选包和人工核对清单。没有登录、上传、创建信任或批准暂存的代码。
const { execFileSync } = require("node:child_process")
const fs = require("node:fs")
const path = require("node:path")
const { tools, buildPackages, packPackages, loadPackedPackages } = require("./build-npm-packages.js")

function prepare(version) {
  if (!/^(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)-rc\.(0|[1-9]\d*)$/.test(version)) throw Error("必须指定独立的 X.Y.Z-rc.N 候选版本")
  const root = path.resolve(__dirname, "../../..")
  const parent = path.join(root, ".tmp")
  fs.mkdirSync(parent, { recursive: true })
  const output = fs.mkdtempSync(path.join(parent, "npm-candidate-"))
  const dist = path.join(output, "dist")
  fs.mkdirSync(dist)
  for (const [tool, { platforms }] of Object.entries(tools)) {
    for (const id of platforms) {
      const [os, arch] = id.replace("win32", "windows").replace("x64", "amd64").split("-")
      const file = [tool, os, arch].join("-") + (os === "windows" ? ".exe" : "")
      execFileSync("go", ["build", "-trimpath", "-ldflags",
        "-s -w -X github.com/wcpe/JianManager/internal/version.Version=jm-cli[" + version + "]",
        "-o", path.join(dist, file), "./apps/" + tool], {
        cwd: root, stdio: "inherit", env: { ...process.env, GOOS: os, GOARCH: arch, CGO_ENABLED: "0" },
      })
    }
  }
  packPackages(buildPackages({ version, output, dist }), output, process.env)
  const folder = path.join(output, "packs")
  const packages = loadPackedPackages(folder, version)
  const review = packages.map(pkg => ({
    package: pkg.name,
    archive: path.basename(pkg.file),
    integrity: pkg.integrity,
    check: "npm trust list " + pkg.name,
    bind: "npm trust github " + pkg.name + " --repo wcpe/JianManager --file release.yml --allow-publish",
  }))
  fs.writeFileSync(path.join(folder, "review.json"), JSON.stringify(review, null, 2) + "\n")
  console.log("已在本地生成九个候选包及核对清单，未上传", folder)
}

if (require.main === module) {
  if (process.argv.length !== 3) throw Error("仅接受一个候选版本参数")
  prepare(process.argv[2])
}
module.exports = { prepare }
