import { Button } from '@nextui-org/react';
import { useState } from 'react';
import { t } from '../i18n';
import { formatJSON } from '../utils/formatJSON';

export interface ConfigPatchState {
  draft: string;
  published: boolean;
  pending: boolean;
  revision: string;
  publication_pending?: boolean;
  publication_error?: string;
  published_error?: string;
}

export interface ConfigPatchChange {
  op: string;
  path: string;
  from?: string;
  matched_path?: string;
}

const examples = [
  {
    label: '按标签修改出站',
    operation: { op: 'add', select: '$.outbounds[?@.tag == "DIRECT"]', path: '/connect_timeout', value: '5s' },
  },
  {
    label: '在 DNS 劫持后插入规则',
    operation: {
      op: 'insert_after',
      select: '$.route.rules[?@.action == "hijack-dns" && @.protocol == "dns"]',
      value: { domain_suffix: ['example.test'], action: 'route', outbound: 'DIRECT' },
    },
  },
  {
    label: '追加混合入站',
    operation: { op: 'add', path: '/inbounds/-', value: { type: 'mixed', tag: 'work-in', listen: '127.0.0.1', listen_port: 2081 } },
  },
];

const operationLabels: Record<string, string> = {
  add: '添加', replace: '替换', remove: '删除', test: '检查', move: '移动', copy: '复制',
  insert_before: '前插', insert_after: '后插',
};

interface Props {
  state: ConfigPatchState;
  value: string;
  dirty: boolean;
  conflict: boolean;
  busy: string;
  error: string;
  changes: ConfigPatchChange[];
  onChange: (value: string) => void;
  onReset: () => void;
  onKeepEdits: () => void;
  onSave: (draft: string) => void;
}

export default function ConfigPatchEditor({ state, value, dirty, conflict, busy, error, changes, onChange, onReset, onKeepEdits, onSave }: Props) {
  const [inputError, setInputError] = useState('');
  const draft = value.trim();
  const blank = !draft;
  const empty = blank || /^\[\s*\]$/.test(draft);
  const disabled = Boolean(busy);
  const status = conflict ? t('草案版本冲突')
    : dirty ? t('有未保存的编辑')
      : error ? t('预览失败')
        : state.publication_pending ? t('发布待恢复')
          : state.published_error ? t('已发布补丁失效')
            : state.pending ? t('草案待发布')
              : state.published ? t('已发布')
                : t('未配置');

  const changeDraft = (text: string) => {
    setInputError('');
    onChange(text);
  };

  const validateDraft = () => {
    try {
      const operations: unknown = JSON.parse(draft || '[]');
      if (Array.isArray(operations)) return true;
      setInputError(t('草案必须是 JSON 操作数组。'));
    } catch {
      setInputError(t('JSON 语法有误，请检查括号、引号与逗号。'));
    }
    return false;
  };

  const appendExample = (operation: object) => {
    if (!validateDraft()) return;
    const example = JSON.stringify(operation);
    // Retain the draft's original JSON tokens, including large numeric values.
    const combined = empty ? `[${example}]` : `${draft.slice(0, -1)},${example}]`;
    changeDraft(formatJSON(combined));
  };

  return (
    <details className="rounded-[4px] border border-zinc-200 dark:border-white/[0.1]">
      <summary className="cursor-pointer px-4 py-3 text-sm font-medium text-zinc-900 dark:text-zinc-100">
        {t('高级配置补丁')} <span role="status" className="ml-2 text-xs font-normal text-zinc-500 dark:text-zinc-400">{status}</span>
      </summary>
      <div className="space-y-3 border-t border-zinc-200 p-4 dark:border-white/[0.1]">
        <p id="config-patch-help" className="text-xs leading-relaxed text-zinc-600 dark:text-zinc-400">
          {t('用')} <code>select</code> {t('按 JSONPath 查找节点，每条必须恰好命中一个。只写')} <code>path</code> {t('时使用 JSON Patch 的固定路径。')}
        </p>
        <details className="rounded-[4px] border border-zinc-200 px-3 py-2 text-xs leading-relaxed text-zinc-600 dark:border-white/[0.12] dark:text-zinc-400">
          <summary className="cursor-pointer font-medium">{t('路径和操作说明')}</summary>
          <ul className="mt-2 list-disc space-y-1 pl-4">
            <li>{t('同时使用')} <code>select</code> {t('和')} <code>path</code> {t('时，路径从命中的节点起算。省略路径可直接替换、删除或检查该节点。')}</li>
            <li><code>insert_before</code> {t('与')} <code>insert_after</code> {t('在命中的数组元素前后插入，无需填写')} <code>path</code>{t('。')}</li>
            <li>{t('操作按草案顺序执行。保存并预览后，在下方校验和发布。发布空数组可移除补丁。')}</li>
          </ul>
        </details>
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs text-zinc-600 dark:text-zinc-400">{empty ? t('填入示例') : t('追加示例')}</span>
          {examples.map(({ label, operation }) => (
            <Button key={label} size="sm" variant="flat" isDisabled={disabled} onPress={() => appendExample(operation)}>{t(label)}</Button>
          ))}
        </div>
        <label className="block text-xs font-medium text-zinc-800 dark:text-zinc-200" htmlFor="config-patch-draft">{t('补丁草案')}</label>
        <textarea
          id="config-patch-draft"
          aria-describedby={inputError || error ? 'config-patch-help config-patch-error' : 'config-patch-help'}
          aria-invalid={Boolean(inputError || error) || undefined}
          className="w-full resize-y rounded-[4px] border border-zinc-300 bg-white p-3 font-mono text-xs leading-relaxed text-zinc-900 focus:border-[#ff5722] focus:outline-none dark:border-white/[0.15] dark:bg-[#07080b] dark:text-zinc-100"
          rows={9}
          spellCheck={false}
          value={value}
          onChange={(event) => changeDraft(event.target.value)}
          disabled={disabled}
        />
        {(inputError || error) && (
          <p id="config-patch-error" role="alert" className="break-words text-xs text-rose-600 dark:text-rose-400">{inputError || error}</p>
        )}
        {conflict && (
          <div className="space-y-2 text-xs">
            <p role="alert" className="text-amber-700 dark:text-amber-400">{t('服务器上的草案已变化。请核对当前草案，再决定是否保留本地编辑。')}</p>
            <label className="block font-medium" htmlFor="config-patch-latest">{t('服务器上的当前草案')}</label>
            <textarea
              id="config-patch-latest"
              className="w-full resize-y rounded-[4px] border border-zinc-300 bg-transparent p-3 font-mono dark:border-white/[0.15]"
              rows={6}
              readOnly
              value={state.draft || '[]'}
            />
            <Button size="sm" variant="flat" isDisabled={disabled} onPress={onKeepEdits}>{t('已核对，保留本地编辑')}</Button>
          </div>
        )}
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="solid" className="bg-[#ff5722] font-medium text-black" isLoading={busy === 'patch'} isDisabled={disabled || !dirty || conflict} onPress={() => { if (validateDraft()) onSave(draft); }}>{t('保存并预览')}</Button>
          <Button size="sm" variant="light" isDisabled={disabled || blank} onPress={() => { if (validateDraft()) changeDraft(formatJSON(draft)); }}>{t('格式化')}</Button>
          {!empty && <Button size="sm" variant="light" isDisabled={disabled} onPress={() => changeDraft('[]')}>{t('清空草案')}</Button>}
          {dirty && <Button size="sm" variant="light" isDisabled={disabled} onPress={() => { setInputError(''); onReset(); }}>{t('放弃编辑')}</Button>}
        </div>
        {!dirty && changes.length > 0 && (
          <div className="space-y-1 text-xs text-zinc-600 dark:text-zinc-400">
            <p className="font-medium">{t('操作预览（{p1} 条）', { p1: changes.length })}</p>
            <ol className="max-h-56 divide-y divide-zinc-200 overflow-auto rounded-[4px] border border-zinc-200 dark:divide-white/[0.12] dark:border-white/[0.12]">
              {changes.map(({ op, path, from, matched_path }, index) => (
                <li key={index} className="space-y-1 break-all px-3 py-2">
                  <div className="flex flex-wrap items-baseline gap-x-2">
                    <span className="font-medium text-zinc-800 dark:text-zinc-200">{index + 1}. {t(operationLabels[op] ?? op)}</span>
                    <code>{op === 'move' || op === 'copy' ? `${from || t('（根）')} → ` : ''}{path || t('（根）')}</code>
                  </div>
                  {matched_path !== undefined && <div>{t('命中节点')} <code>{matched_path || t('（根）')}</code></div>}
                </li>
              ))}
            </ol>
          </div>
        )}
      </div>
    </details>
  );
}
