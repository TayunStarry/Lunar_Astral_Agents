#!/usr/bin/env node
// NapCat 一键配置（Node.js 实现）
//
// 功能与旧 PowerShell 脚本一致：
//   - 下载 NapCat 官方发行包（支持镜像回退与本地 zip）
//   - SHA256 校验、压缩包结构校验、安全解压
//   - 生成 config/onebot11_<QQ>.json（HTTP 与正向 WS 共用 token）
//   - 把实际端口写进仓库共享的 local_data/lunar_config.json（只补空值）
//
// 用法：node scripts/setup-napcat.mjs --qq 123456789 [--package shell|onekey] [--dry-run]

import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import zlib from 'node:zlib';
import { Readable } from 'node:stream';
import { pipeline } from 'node:stream/promises';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';

const PACKAGE_FILES = {
  shell: 'NapCat.Shell.zip',
  onekey: 'NapCat.Shell.Windows.OneKey.zip',
};

// 官方 Releases 上 v4.18.42 的资产摘要（查询日期 2026-11-05）。
const KNOWN_DIGESTS = {
  'v4.18.42|shell': '02e5ff0f79916c1e04c81c1b4590056406fb4293f1f1300c955e71fd08b2829d',
  'v4.18.42|onekey': '46c3ec155aa61f12e89bbf97013a21243d00b0019b5565992a88852d7627f39c',
};

const REQUIRED_ENTRIES = {
  shell: ['launcher.bat', 'napcat.mjs', 'config/napcat.json'],
  onekey: ['NapCatInstaller.exe'],
};

function step(text) {
  console.log(`\n== ${text} ==`);
}

function warn(text) {
  console.warn(`[警告] ${text}`);
}

function httpError(status) {
  return new Error(`HTTP ${status}`);
}

function trimSlash(s) {
  return s.replace(/\/+$/, '');
}

function parseCli() {
  const { values } = parseArgs({
    options: {
      qq: { type: 'string', short: 'q' },
      dest: { type: 'string', short: 'd' },
      package: { type: 'string', short: 'p', default: 'shell' },
      version: { type: 'string', short: 'v', default: 'v4.18.42' },
      'http-port': { type: 'string', default: '3000' },
      'ws-port': { type: 'string', default: '3001' },
      'bind-host': { type: 'string', default: '127.0.0.1' },
      token: { type: 'string', short: 't', default: '' },
      force: { type: 'boolean', short: 'f', default: false },
      'dry-run': { type: 'boolean', default: false },
      'no-mirror': { type: 'boolean', default: false },
      mirror: { type: 'string' },
      'zip-path': { type: 'string' },
      sha256: { type: 'string' },
      help: { type: 'boolean', short: 'h', default: false },
    },
    allowPositionals: false,
  });
  return values;
}

function printHelp() {
  console.log(`用法: node scripts/setup-napcat.mjs --qq <QQ号> [选项]

必填:
  --qq, -q <号>           要登录的 QQ 号（5-12 位数字）

选项:
  --dest, -d <目录>       安装目录，默认当前目录下的 napcat
  --package, -p <类型>    shell（默认，便携包）或 onekey（一键安装器）
  --version, -v <版本>    默认 v4.18.42
  --http-port <端口>      NapCat HTTP 端口，默认 3000
  --ws-port <端口>        NapCat 正向 WebSocket 端口，默认 3001
  --bind-host <地址>      监听地址，默认 127.0.0.1
  --token, -t <token>     HTTP 与 WS 共用 token，默认空
  --force, -f             已存在 onebot11_<QQ>.json 时覆盖（覆盖前备份）
  --dry-run               干跑：不下载、不解压、不写 NapCat 配置
  --no-mirror             只走 GitHub 官方地址
  --mirror <前缀>         指定镜像前缀，例如 https://gh-proxy.com/
  --zip-path <文件>       使用本地已下载的官方压缩包
  --sha256 <摘要>         期望的 SHA256
  --help, -h              显示帮助
`);
}

function validatePort(name, raw) {
  const n = Number.parseInt(raw, 10);
  if (!Number.isInteger(n) || n < 1 || n > 65535) {
    throw new Error(`${name} 不是有效端口: ${raw}`);
  }
  return n;
}

async function downloadPackage({ packageFile, version, outFile, mirror, noMirror }) {
  const official = `https://github.com/NapNeko/NapCatQQ/releases/download/${version}/${packageFile}`;
  const urls = [];
  if (mirror) {
    urls.push(`${trimSlash(mirror)}/${official}`);
  } else {
    urls.push(official);
    if (!noMirror) {
      urls.push(`https://gh-proxy.com/${official}`);
      urls.push(`https://ghproxy.net/${official}`);
    }
  }

  for (const url of urls) {
    console.log(`[下载] ${url}`);
    try {
      const res = await fetch(url, { redirect: 'follow', signal: AbortSignal.timeout(600000) });
      if (!res.ok) throw httpError(res.status);
      await pipeline(Readable.fromWeb(res.body), fs.createWriteStream(outFile));
      const size = fs.statSync(outFile).size;
      if (size < 102400) throw new Error('下载内容过小，可能被重定向到错误页面');
      console.log(`[下载] 成功（来源: ${url}）`);
      return url;
    } catch (err) {
      warn(`[下载] 失败: ${err.message}`);
      try {
        fs.rmSync(outFile, { force: true });
      } catch {
        // 忽略清理失败
      }
    }
  }

  throw new Error(`无法下载 ${packageFile}。请手动从 ${official} 下载后，用 --zip-path 指定该文件。`);
}

// ---------- ZIP 读取与安全解压 ----------

const CRC_TABLE = (() => {
  const table = new Uint32Array(256);
  for (let i = 0; i < 256; i += 1) {
    let c = i;
    for (let k = 0; k < 8; k += 1) {
      c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
    table[i] = c >>> 0;
  }
  return table;
})();

function crc32(buf) {
  let c = 0xffffffff;
  for (const b of buf) {
    c = CRC_TABLE[(c ^ b) & 0xff] ^ (c >>> 8);
  }
  return (c ^ 0xffffffff) >>> 0;
}

function findEndOfCentralDirectory(buf) {
  const min = Math.max(0, buf.length - 65557);
  for (let i = buf.length - 22; i >= min; i -= 1) {
    if (buf.readUInt32LE(i) === 0x06054b50) {
      const commentLen = buf.readUInt16LE(i + 20);
      if (i + 22 + commentLen === buf.length) return i;
    }
  }
  throw new Error('不是有效的 zip（找不到中央目录）');
}

function safeEntryName(name) {
  const normalized = name.replace(/\\/g, '/');
  if (!normalized || normalized.startsWith('/') || /^[A-Za-z]:/.test(normalized)) {
    throw new Error(`压缩包里有非法绝对路径: ${name}`);
  }
  const parts = normalized.split('/');
  if (parts.some((p) => p === '..')) {
    throw new Error(`压缩包里有越界路径: ${name}`);
  }
  return parts.filter((p) => p && p !== '.').join(path.sep);
}

function readZipEntries(zipFile) {
  const buf = fs.readFileSync(zipFile);
  const eocd = findEndOfCentralDirectory(buf);
  const count = buf.readUInt16LE(eocd + 10);
  const cdOffset = buf.readUInt32LE(eocd + 16);

  const entries = [];
  let p = cdOffset;
  for (let i = 0; i < count; i += 1) {
    if (buf.readUInt32LE(p) !== 0x02014b50) throw new Error('zip 中央目录损坏');
    const flags = buf.readUInt16LE(p + 8);
    const method = buf.readUInt16LE(p + 10);
    const crc = buf.readUInt32LE(p + 16);
    const compSize = buf.readUInt32LE(p + 20);
    const uncompSize = buf.readUInt32LE(p + 24);
    const nameLen = buf.readUInt16LE(p + 28);
    const extraLen = buf.readUInt16LE(p + 30);
    const commentLen = buf.readUInt16LE(p + 32);
    const localOffset = buf.readUInt32LE(p + 42);
    const name = buf.toString(flags & 0x800 ? 'utf8' : 'latin1', p + 46, p + 46 + nameLen);

    if (buf.readUInt32LE(localOffset) !== 0x04034b50) throw new Error(`zip 条目损坏: ${name}`);
    const localNameLen = buf.readUInt16LE(localOffset + 26);
    const localExtraLen = buf.readUInt16LE(localOffset + 28);
    const dataStart = localOffset + 30 + localNameLen + localExtraLen;
    const raw = buf.subarray(dataStart, dataStart + compSize);

    let data;
    if (method === 0) {
      data = raw;
    } else if (method === 8) {
      data = zlib.inflateRawSync(raw);
    } else {
      throw new Error(`不支持的 zip 压缩方式 ${method}: ${name}`);
    }
    if (data.length !== uncompSize) throw new Error(`zip 解压大小不符: ${name}`);
    if (crc32(data) !== crc) throw new Error(`zip CRC 校验失败: ${name}`);

    entries.push({ name, isDir: name.endsWith('/'), data });
    p += 46 + nameLen + extraLen + commentLen;
  }
  return entries;
}

function testPackageStructure(zipFile, required) {
  const names = new Set(readZipEntries(zipFile).map((e) => e.name.replace(/\\/g, '/')));
  const missing = required.filter((name) => !names.has(name));
  if (missing.length > 0) {
    throw new Error(`压缩包结构不符，缺少: ${missing.join(', ')}`);
  }
  console.log(`[校验] 压缩包结构正常，共 ${names.size} 个条目`);
}

function expandZip(zipFile, target) {
  const entries = readZipEntries(zipFile);
  for (const entry of entries) {
    const rel = safeEntryName(entry.name);
    if (!rel) continue;
    const full = path.join(target, rel);
    if (entry.isDir) {
      fs.mkdirSync(full, { recursive: true });
      continue;
    }
    fs.mkdirSync(path.dirname(full), { recursive: true });
    fs.writeFileSync(full, entry.data);
  }
}

// ---------- 配置生成 ----------

function utcTimestamp() {
  return new Date().toISOString().replace(/[-:T]/g, '').slice(0, 14);
}

function writeOneBotConfig({
  filePath, httpPort, wsPort, host, token, overwrite,
}) {
  if (fs.existsSync(filePath)) {
    const backup = `${filePath}.bak-${utcTimestamp()}`;
    fs.copyFileSync(filePath, backup);
    console.log(`[配置] 已备份原配置: ${backup}`);
    if (!overwrite) {
      console.log('[配置] 目标配置已存在，默认不覆盖。确需覆盖请加 --force。');
      return false;
    }
  }

  const config = {
    network: {
      httpServers: [
        {
          name: 'yaraflow-http',
          enable: true,
          port: httpPort,
          host,
          enableCors: true,
          enableWebsocket: false,
          messagePostFormat: 'array',
          token,
          debug: false,
        },
      ],
      httpSseServers: [],
      httpClients: [],
      websocketServers: [
        {
          name: 'yaraflow-ws',
          enable: true,
          host,
          port: wsPort,
          messagePostFormat: 'array',
          reportSelfMessage: false,
          token,
          enableForcePushEvent: true,
          debug: false,
          heartInterval: 30000,
        },
      ],
      websocketClients: [],
      plugins: [],
    },
    musicSignUrl: '',
    enableLocalFile2Url: false,
    parseMultMsg: false,
    imageDownloadProxy: '',
  };

  fs.mkdirSync(path.dirname(filePath), { recursive: true });
  fs.writeFileSync(filePath, JSON.stringify(config, null, 2), 'utf8');

  const parsed = JSON.parse(fs.readFileSync(filePath, 'utf8'));
  if (!Array.isArray(parsed.network?.httpServers) || !Array.isArray(parsed.network?.websocketServers)) {
    throw new Error(`生成的配置结构异常（httpServers/websocketServers 不是数组）: ${filePath}`);
  }
  if (parsed.network.httpServers[0].port !== httpPort || parsed.network.websocketServers[0].port !== wsPort) {
    throw new Error(`生成的配置端口与参数不一致: ${filePath}`);
  }
  console.log(`[配置] 已写入: ${filePath}`);
  return true;
}

function syncAdapterConfig({
  repoRoot, httpPort, wsPort, host, token, dryRun,
}) {
  step('写入本项目适配器配置');
  const configPath = path.join(repoRoot, 'local_data', 'lunar_config.json');
  const httpUrl = `http://${host}:${httpPort}`;
  const wsUrl = `ws://${host}:${wsPort}`;

  if (!fs.existsSync(configPath)) {
    if (dryRun) {
      console.log(`[干跑] 将创建 ${configPath}：napcat_http_url=${httpUrl} napcat_ws_server=${wsUrl}`);
      return;
    }
    fs.mkdirSync(path.dirname(configPath), { recursive: true });
    const config = {
      qq_adapter: {
        napcat_ws_server: wsUrl,
        napcat_http_url: httpUrl,
        napcat_ws_token: token,
        lunar_core_url: 'http://127.0.0.1:36789',
        lunar_ws_server: 'ws://127.0.0.1:36789/ws',
      },
    };
    fs.writeFileSync(configPath, JSON.stringify(config, null, 2), 'utf8');
    console.log(`[配置] 已创建 ${configPath}（其余栏目由 YaraFlow 首次启动补齐）`);
    return;
  }

  const config = JSON.parse(fs.readFileSync(configPath, 'utf8'));
  if (!config.qq_adapter || typeof config.qq_adapter !== 'object' || Array.isArray(config.qq_adapter)) {
    config.qq_adapter = {};
  }
  const adapter = config.qq_adapter;
  const changes = [];

  // 只补缺失/为空的字段，绝不覆盖用户已有的非空值。
  if (!Object.hasOwn(adapter, 'napcat_http_url')) {
    adapter.napcat_http_url = httpUrl;
    changes.push(`napcat_http_url=${httpUrl}（新增）`);
  } else if (!String(adapter.napcat_http_url ?? '').trim()) {
    adapter.napcat_http_url = httpUrl;
    changes.push(`napcat_http_url=${httpUrl}（原为空）`);
  }

  if (!Object.hasOwn(adapter, 'napcat_ws_server')) {
    adapter.napcat_ws_server = wsUrl;
    changes.push(`napcat_ws_server=${wsUrl}（新增）`);
  } else if (!String(adapter.napcat_ws_server ?? '').trim()) {
    adapter.napcat_ws_server = wsUrl;
    changes.push(`napcat_ws_server=${wsUrl}（原为空）`);
  }

  if (token) {
    if (!Object.hasOwn(adapter, 'napcat_ws_token')) {
      adapter.napcat_ws_token = token;
      changes.push('napcat_ws_token=<与 NapCat 一致的 token>（新增）');
    } else if (!String(adapter.napcat_ws_token ?? '').trim()) {
      adapter.napcat_ws_token = token;
      changes.push('napcat_ws_token=<与 NapCat 一致的 token>（原为空）');
    }
  }

  if (changes.length === 0) {
    console.log(`[配置] ${configPath} 已有有效值，保持不动`);
    return;
  }
  if (dryRun) {
    console.log(`[干跑] 将更新 ${configPath}: ${changes.join('; ')}`);
    return;
  }
  fs.writeFileSync(configPath, JSON.stringify(config, null, 2), 'utf8');
  console.log(`[配置] 已更新 ${configPath}: ${changes.join('; ')}`);
}

function testAdapterConfig({
  repoRoot, httpPort, wsPort, host,
}) {
  step('自检 lunar_config.json');
  const configPath = path.join(repoRoot, 'local_data', 'lunar_config.json');
  if (!fs.existsSync(configPath)) {
    throw new Error(`未找到 ${configPath}：请先启动一次 YaraFlow 生成配置，再重跑本脚本。`);
  }
  const config = JSON.parse(fs.readFileSync(configPath, 'utf8'));
  const httpUrl = String(config.qq_adapter?.napcat_http_url ?? '');
  if (!httpUrl.trim()) {
    const expected = `http://${host}:${httpPort}`;
    throw new Error(
      `自检失败：qq_adapter.napcat_http_url 为空。留空会推导成 http://${host}:${wsPort}（WS 端口），`
      + `而 NapCat 的 HTTP 在 http://${host}:${httpPort}，当前部署下会取不到数据。请把它显式写成 ${expected}。`,
    );
  }
  console.log(`[自检] napcat_http_url = ${httpUrl}（非空，不会被推导覆盖）`);
  if (!String(config.qq_adapter?.napcat_ws_token ?? '').trim()) {
    warn('qq_adapter.napcat_ws_token 为空；若 NapCat 设置了 token，会导致 401/403。');
  }
}

function showNextSteps({
  installDir, qq, httpPort, wsPort, bindHost, token,
}) {
  step('下一步（必须由你完成）');
  console.log('1. 启动 NapCat:');
  console.log(`      ${path.join(installDir, 'launcher.bat')}        (Windows 10 用 launcher-win10.bat)`);
  console.log('2. 扫码登录 QQ:');
  console.log('      打开 http://127.0.0.1:6099/webui ，按页面提示用手机 QQ 扫码');
  console.log('      扫码后 WebUI token 会刷新，请从控制台日志或 config/webui.json 重新获取');
  console.log('3. 本项目要用的服务器地址（已同步到 lunar_config.json；已有非空值不会被覆盖）:');
  console.log(`      NapCat HTTP      http://127.0.0.1:${httpPort}`);
  console.log(`      NapCat 正向 WS   ws://127.0.0.1:${wsPort}`);
  if (bindHost !== '127.0.0.1') {
    console.log(`      （NapCat 实际监听 ${bindHost}:${httpPort}/${wsPort}；跨机器访问时请把上面的地址改成该主机 IP）`);
  }
  console.log('      YaraFlow 端对应字段 local_data/lunar_config.json -> qq_adapter:');
  console.log(`          napcat_http_url = http://127.0.0.1:${httpPort}`);
  console.log(`          napcat_ws_server = ws://127.0.0.1:${wsPort}`);
  if (token) {
    console.log('      napcat_ws_token  = <你传入的 --token>（必须与 NapCat 两个服务里的 token 一致）');
  } else {
    console.log('      napcat_ws_token  = （空字符串，仅本机回环可用；对外暴露前必须设置 --token）');
  }
  console.log('4. 登录完成后，YaraFlow 内置适配器应打印 成功连接到 napcat');
  console.log(`   群聊需在 lunar_config.json 的 group_list 中加入群号（QQ: ${qq} 所在群)，否则不会转发消息`);
}

async function main() {
  const args = parseCli();
  if (args.help) {
    printHelp();
    return;
  }
  if (!args.qq || !/^\d{5,12}$/.test(args.qq)) {
    throw new Error('--qq 必须是 5-12 位数字的 QQ 号');
  }
  const pkg = String(args.package).toLowerCase();
  if (!PACKAGE_FILES[pkg]) throw new Error(`--package 只支持 shell 或 onekey，收到: ${pkg}`);
  const httpPort = validatePort('--http-port', args['http-port']);
  const wsPort = validatePort('--ws-port', args['ws-port']);
  const host = String(args['bind-host']);
  const token = String(args.token ?? '');
  const dryRun = Boolean(args['dry-run']);
  const dest = path.resolve(args.dest || path.join(process.cwd(), 'napcat'));
  const version = String(args.version);
  const packageFile = PACKAGE_FILES[pkg];

  // 仓库根：<repo>/subsystem/yara_flow/scripts
  const scriptDir = path.dirname(fileURLToPath(import.meta.url));
  const repoRootCandidate = path.resolve(scriptDir, '..', '..', '..');
  const repoRoot = fs.existsSync(path.join(repoRootCandidate, 'subsystem', 'yara_flow'))
    ? repoRootCandidate
    : null;
  if (!repoRoot) {
    warn(`未能定位仓库根目录（期望包含 subsystem/yara_flow）: ${repoRootCandidate}；适配器配置同步将跳过。`);
  }

  console.log(`NapCat 一键配置  |  QQ=${args.qq}  包=${pkg}  版本=${version}`);
  console.log(`目标目录: ${dest}`);
  if (dryRun) {
    console.log('[干跑] 不下载、不解压、不写 NapCat 配置；只同步本项目适配器配置并自检。');
  }

  const installMarker = pkg === 'shell' ? 'launcher.bat' : 'NapCatInstaller.exe';
  const alreadyExtracted = fs.existsSync(path.join(dest, installMarker));

  if (!dryRun && !alreadyExtracted) {
    step('获取官方安装包');
    let zipFile = args['zip-path'];
    let downloaded = false;
    if (zipFile) {
      zipFile = path.resolve(zipFile);
      if (!fs.existsSync(zipFile)) throw new Error(`指定的 --zip-path 不存在: ${zipFile}`);
      console.log(`[下载] 跳过下载，使用本地文件: ${zipFile}`);
    } else {
      zipFile = path.join(os.tmpdir(), `napcat-${packageFile}`);
      const source = await downloadPackage({
        packageFile,
        version,
        outFile: zipFile,
        mirror: args.mirror,
        noMirror: Boolean(args['no-mirror']),
      });
      downloaded = true;
      console.log(`[下载] 实际来源: ${source}`);
    }

    step('校验安装包');
    let expected = null;
    if (args.sha256) {
      expected = String(args.sha256).toLowerCase();
    } else if (KNOWN_DIGESTS[`${version}|${pkg}`]) {
      expected = KNOWN_DIGESTS[`${version}|${pkg}`];
    }
    if (expected) {
      const actual = crypto.createHash('sha256').update(fs.readFileSync(zipFile)).digest('hex');
      if (actual !== expected) {
        throw new Error(`SHA256 校验失败。期望 ${expected}，实际 ${actual}。文件可能被篡改或不完整，已停止。`);
      }
      console.log('[校验] SHA256 与官方摘要一致');
    } else {
      warn('[校验] 该版本没有内置摘要，跳过 SHA256；请自行核对官网摘要或传 --sha256');
    }
    testPackageStructure(zipFile, REQUIRED_ENTRIES[pkg]);

    step('解压');
    fs.mkdirSync(dest, { recursive: true });
    expandZip(zipFile, dest);
    console.log(`[解压] 完成: ${dest}`);

    if (!fs.existsSync(path.join(dest, installMarker))) {
      throw new Error(`解压后未找到预期文件 ${installMarker}，安装包结构可能已变化，请查看 ${dest}`);
    }

    if (downloaded) {
      fs.rmSync(zipFile, { force: true });
    }
  } else if (!dryRun) {
    console.log(`[跳过] 目标目录已存在 ${installMarker}，不再重复下载/解压`);
  }

  if (pkg === 'onekey' && !dryRun) {
    step('一键安装器需要你手动运行');
    console.log(`已解压到: ${dest}`);
    console.log(`请运行: ${path.join(dest, 'NapCatInstaller.exe')}  （GUI 安装，会自动下载 QQ 与 NapCat）`);
    console.log('安装完成后会生成 NapCat.XXXX.Shell 目录；再执行一次本脚本指向该目录以写入配置：');
    console.log(`      node scripts/setup-napcat.mjs --qq ${args.qq} --dest "${path.join(dest, 'NapCat.XXXX.Shell')}"`);
    return;
  }

  if (dryRun) {
    step('生成 OneBot 11 配置（干跑，不写入）');
    console.log(`[干跑] 将写入 ${path.join(dest, 'config', `onebot11_${args.qq}.json`)}：HTTP ${httpPort} / WS ${wsPort}，两个服务共用同一个 token`);
  } else {
    step('生成 OneBot 11 配置');
    const configPath = path.join(dest, 'config', `onebot11_${args.qq}.json`);
    const written = writeOneBotConfig({
      filePath: configPath,
      httpPort,
      wsPort,
      host,
      token,
      overwrite: Boolean(args.force),
    });
    if (!written) console.log('[提示] 配置未改动，仍使用原文件。');
  }

  if (repoRoot) {
    syncAdapterConfig({
      repoRoot, httpPort, wsPort, host, token, dryRun,
    });
    testAdapterConfig({
      repoRoot, httpPort, wsPort, host,
    });
  }

  showNextSteps({
    installDir: dest, qq: args.qq, httpPort, wsPort, bindHost: host, token,
  });

  if (host !== '127.0.0.1' && !token) {
    console.log('');
    warn(`监听地址为 ${host} 但未设置 --token：任何能访问该端口的人都能操作你的 QQ。上线前务必加 --token。`);
  }
}

main().catch((err) => {
  console.log('');
  console.error(`错误: ${err.message}`);
  process.exitCode = 1;
});
