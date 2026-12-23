import assert from 'node:assert/strict';
import test from 'node:test';
import { backendTemplates } from './en.ts';
import { getLocale, setLocale, subscribeLocale, t, translateBackend } from './index.ts';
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

test('only unchanged built-in preset names are localized', async () => {
  await setLocale('en');
  assert.equal(presetLabel('ad-block', '广告拦截'), 'Ad blocking');
  assert.equal(presetLabel('ad-block', '私有网络'), '私有网络');
  assert.equal(presetLabel('custom', '广告拦截'), '广告拦截');
  await setLocale('zh-CN');
  assert.equal(presetLabel('ad-block', '广告拦截'), '广告拦截');
});
