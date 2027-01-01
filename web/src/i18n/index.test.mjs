import assert from 'node:assert/strict';
import test from 'node:test';
import { backendTemplates } from './en.ts';
import { getLocale, initializeLocale, setLocale, subscribeLocale, t, translateBackend } from './index.ts';
import { importedMatchFields } from '../utils/importedRuleEditor.ts';
import { devicePolicyLabels } from '../utils/rulePolicy.ts';
import { describeMatch, presetLabel } from '../utils/rulePresentation.ts';

test('English backend errors keep the complete reason and status', async () => {
  await setLocale('en');
  assert.equal(translateBackend('解析失败: unsupported protocol foo'), 'Parse failed: unsupported protocol foo');
  assert.equal(translateBackend('添加成功，但自动应用配置失败: timeout'), 'Added, but auto-apply failed: timeout');
  assert.equal(translateBackend('无法访问规则集: EOF'), 'Cannot access rule set: EOF');
  assert.equal(translateBackend('规则集不存在 (HTTP 404)'), 'Rule set not found (HTTP 404)');
  assert.equal(translateBackend('配置检查失败: line 1\nline 2'), 'Configuration check failed: line 1\nline 2');
  const detail = 'exit status 1: invalid route\n  line 2: unknown field\r\n';
  assert.equal(translateBackend('配置检查失败: ' + detail), 'Configuration check failed: ' + detail);
  assert.equal(translateBackend('下载 file{1} 失败：EOF'), 'Failed to download file{1}: EOF');
});

test('fixed backend messages only match the entire input', async () => {
  await setLocale('en');
  assert.equal(translateBackend('无效 PID'), 'Invalid PID');
  for (const message of ['无效 PID: 123', '无效 PID\nextra', '未知错误', 'constructor']) {
    assert.equal(translateBackend(message), message);
  }
});

test('every backend template preserves its arguments', async () => {
  await setLocale('en');
  for (const [source, translation] of backendTemplates) {
    let count = 0;
    const message = source.replace(/%[svdwq]/g, () => String(400 + count++));
    const expected = translation.replace(/\{(\d+)\}/g, (_, i) => String(400 + Number(i)));
    assert.equal(translateBackend(message), expected, source);
    for (let i = 0; i < count; i++) assert.ok(expected.includes(String(400 + i)), source);
  }
});

test('switching languages updates rule labels and backend messages without reimporting modules', async () => {
  await setLocale('zh-CN');
  const changes = [];
  const unsubscribe = subscribeLocale(() => changes.push([getLocale(), t(devicePolicyLabels.split)]));
  try {
    await setLocale('en');
    assert.equal(t(importedMatchFields.domain), 'Exact domain');
    assert.match(describeMatch({ domain: 'example.org' }).traffic, /^Domain/);
    assert.equal(translateBackend('解析失败: EOF'), 'Parse failed: EOF');
    await setLocale('zh-CN');
    assert.equal(t(importedMatchFields.domain), '完整域名');
    assert.equal(describeMatch({ domain: 'example.org' }).traffic, '域名：example.org');
    assert.equal(translateBackend('解析失败: EOF'), '解析失败: EOF');
    assert.deepEqual(changes, [['en', 'Split routing (recommended)'], ['zh-CN', '普通分流（推荐）']]);
  } finally {
    unsubscribe();
  }
});

test('known runtime, gateway, update and nested parser errors render in English', async () => {
  await setLocale('en');
  assert.equal(translateBackend('受管内核未运行'), 'The managed core is not running');
  assert.equal(translateBackend('网关辅助服务不可用: dial unix: EOF'), 'Gateway helper unavailable: dial unix: EOF');
  assert.equal(translateBackend('无法连接 GitHub，请检查网络或配置 GitHub 代理'),
    'Cannot connect to GitHub. Check your network or configure a GitHub proxy.');
  assert.equal(translateBackend('解析失败: 不支持的协议: foo'), 'Parse failed: unsupported protocol foo');
  assert.equal(translateBackend('解析失败: 解析服务器地址失败: 无效的端口: xyz'), 'Parse failed: invalid port xyz');
  assert.equal(translateBackend('解析失败: 未知原因\nline 2'), 'Parse failed: 未知原因\nline 2');
  await setLocale('zh-CN');
  assert.equal(translateBackend('解析失败: 不支持的协议: foo'), '解析失败: 不支持的协议: foo');
});

test('gateway preflight findings render in English with their details', async () => {
  await setLocale('en');
  assert.equal(translateBackend('LAN DNS 端口已被其他实例占用'), 'The LAN DNS port is in use by another instance');
  assert.equal(
    translateBackend('检测到无法确认归属的策略路由；请先核对或隔离该规则，管理器不会自动改写路由（IPv4 规则：1000: from 192.0.2.0/24 lookup 200）'),
    'A policy routing rule of unknown ownership was detected; review or isolate it first. The manager will not rewrite routes automatically (IPv4 rule: 1000: from 192.0.2.0/24 lookup 200)');
  assert.equal(
    translateBackend('规则集文件不存在，应用后内核将无法启动： geosite-netflix（HTTP 404）： http://127.0.0.1:18765/geosite-netflix.srs'),
    'Rule set file not found; the core would fail to start after applying: geosite-netflix (HTTP 404): http://127.0.0.1:18765/geosite-netflix.srs');
  assert.match(
    translateBackend('以下规则集文件不存在，未应用配置；请修正或停用引用它们的规则，或检查规则集下载地址：\na（HTTP 404）： http://x/a\nb（HTTP 410）： http://x/b'),
    /download URL:\na（HTTP 404）： http:\/\/x\/a\nb（HTTP 410）： http:\/\/x\/b$/);
  assert.equal(
    translateBackend('候选配置应用失败，已恢复原配置和进程: sing-box 未能持续运行: FATAL[0000] start service'),
    'Candidate apply failed; the original configuration and process were restored. sing-box did not keep running: FATAL[0000] start service');
});

test('only unchanged built-in preset names are localized', async () => {
  await setLocale('en');
  assert.equal(presetLabel('ad-block', '广告拦截'), 'Ad blocking');
  assert.equal(presetLabel('ad-block', '私有网络'), '私有网络');
  assert.equal(presetLabel('custom', '广告拦截'), '广告拦截');
  await setLocale('zh-CN');
  assert.equal(presetLabel('ad-block', '广告拦截'), '广告拦截');
});

test('nested patch and publication errors translate every layer', async () => {
  await setLocale('en');
  assert.equal(
    translateBackend('配置补丁第 1 条：select 命中 0 个节点，需要恰好命中 1 个'),
    'Configuration patch operation 1: select matched 0 nodes; it must match exactly 1');
  assert.equal(
    translateBackend('JSON Patch 第 1 条操作 test "/log/level" 失败，请检查路径和目标值'),
    'JSON Patch operation 1 test "/log/level" failed. Check the path and target value.');
  assert.equal(
    translateBackend('补丁发布尚未恢复: 运行配置已在补丁发布之外变更'),
    'Patch publication has not recovered: The running configuration changed outside patch publication');
  assert.equal(translateBackend('网关配置请在「部署与设备」中应用'), 'Apply gateway configuration on the Deployment page');
  await setLocale('zh-CN');
});

test('the initial language follows English browsers, defaults to Chinese and respects a saved choice', async (context) => {
  const originals = ['navigator', 'localStorage'].map((key) => [key, Object.getOwnPropertyDescriptor(globalThis, key)]);
  context.after(() => {
    for (const [key, descriptor] of originals) {
      if (descriptor) Object.defineProperty(globalThis, key, descriptor);
      else delete globalThis[key];
    }
  });
  const start = async (language, saved = null) => {
    Object.defineProperty(globalThis, 'navigator', { value: { language }, configurable: true });
    Object.defineProperty(globalThis, 'localStorage', { value: { getItem: () => saved, setItem() {} }, configurable: true });
    await initializeLocale();
    return getLocale();
  };
  for (const language of ['en', 'en-US', 'EN-gb']) assert.equal(await start(language), 'en', language);
  for (const language of ['zh-CN', 'zh-TW', 'zh', 'ja-JP', 'de', 'enm', '', undefined]) assert.equal(await start(language), 'zh-CN', String(language));
  assert.equal(await start('en-US', 'zh-CN'), 'zh-CN');
  assert.equal(await start('ja-JP', 'en'), 'en');
  assert.equal(await start('ja-JP', 'unknown'), 'zh-CN');
});
