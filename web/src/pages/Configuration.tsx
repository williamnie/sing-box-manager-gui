import { useCallback, useEffect, useState } from 'react';
import { Button } from '@nextui-org/react';
import { isAxiosError } from 'axios';
import { Link } from 'react-router-dom';
import { configApi, errorMessage, gatewayApi } from '../api';
import { useStore } from '../store';
import ConfirmModal from '../components/ConfirmModal';
import { toast } from '../components/Toast';
import ConfigPreview from '../components/ConfigPreview';
import type { ConfigPreviewInfo } from '../components/ConfigPreview';
import ConfigPatchEditor from '../components/ConfigPatchEditor';
import type { ConfigPatchChange, ConfigPatchState } from '../components/ConfigPatchEditor';
import { t, translateBackend } from '../i18n';

interface ConfigVersion {name: string; hash: string; updated_at: string; bytes: number; preview: string; preview_info?: ConfigPreviewInfo}
interface ConfigDiff { current: string; candidate: string; changed: boolean; current_info?: ConfigPreviewInfo; candidate_info?: ConfigPreviewInfo; patch_changes?: ConfigPatchChange[] | null; patch_revision?: string }

export default function Configuration() {
  const [versions, setVersions] = useState<ConfigVersion[]>([]);
  const [restoreHash,setRestoreHash] = useState('');
  const [diff, setDiff] = useState<ConfigDiff | null>(null);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [patchError, setPatchError] = useState('');
  const [checkResult, setCheckResult] = useState('');
  const [checkedRevision, setCheckedRevision] = useState('');
  const [patch, setPatch] = useState<ConfigPatchState | null>(null);
  const [patchInput, setPatchInput] = useState<{ text: string; revision: string } | null>(null);
  const [confirm, setConfirm] = useState(false);
  const [platform, setPlatform] = useState(t('未知'));
  const [gatewayEnabled, setGatewayEnabled] = useState(false);
  const settings = useStore((state) => state.settings);
  const refreshStatus = useStore((state) => state.fetchServiceStatus);
  const patchDraft = patch?.draft || '[]';
  const patchText = patchInput?.text ?? patchDraft;
  const patchDirty = patchText !== patchDraft;
  const patchConflict = patchDirty && patchInput?.revision !== patch?.revision;
  const patchPending = patch?.pending ?? false;
  const patchPreview = diff?.patch_revision && diff.patch_revision === patch?.revision ? diff : null;
  const gateway = settings?.deployment_role === 'gateway';
  const canApplyHere = !gateway || (gatewayEnabled && patchPending);
  const publicationPending = patch?.publication_pending ?? false;
  const publicationError = patch?.publication_error ?? '';
  const publishedError = patch?.published_error ?? '';

  const refresh = useCallback(async () => {
    setBusy('preview'); setError(''); setPatchError(''); setCheckedRevision(''); setCheckResult('');
    const [preview, deployment, history, patchState] = await Promise.allSettled([
      configApi.diff(), gatewayApi.status(), configApi.versions(), configApi.getPatch(),
    ]);
    const candidate: ConfigDiff | null = preview.status === 'fulfilled' ? preview.value.data.data : null;
    const savedPatch: ConfigPatchState | null = patchState.status === 'fulfilled' ? patchState.value.data.data : null;
    const previewStale = candidate && savedPatch && candidate.patch_revision !== savedPatch.revision;
    setDiff(previewStale ? null : candidate);
    if (previewStale) setPatchError(t('补丁草案在预览期间已变化，请重新拉取对比'));
    if (preview.status === 'rejected') setPatchError(errorMessage(preview.reason, t('候选配置预览失败')));
    if (deployment.status === 'fulfilled') {
      setPlatform(deployment.value.data.data.platform);
      setGatewayEnabled(deployment.value.data.data.enabled);
    }
    if (history.status === 'fulfilled') setVersions(history.value.data.data);
    if (savedPatch) setPatch(savedPatch);
    const failed = [patchState, deployment, history].find((result) => result.status === 'rejected');
    if (failed?.status === 'rejected') setError(errorMessage(failed.reason, t('配置预览失败')));
    setBusy('');
  }, []);
  useEffect(() => { void refresh(); }, [refresh]);

  const editPatch = (value: string | null) => {
    if (!patch) return;
    setPatchInput((current) => value === null || value === patchDraft
      ? null
      : { text: value, revision: current?.revision ?? patch.revision });
    setCheckedRevision('');
    setCheckResult('');
    if (value !== null) setPatchError('');
  };

  const savePatch = async (draft: string) => {
    if (!patchInput || patchConflict) return;
    setBusy('patch'); setPatchError('');
    try {
      const response = await configApi.savePatch(draft, patchInput.revision);
      setPatch(response.data.data);
      setPatchInput(null);
      await refresh();
    } catch (cause) {
      if (isAxiosError(cause) && cause.response?.status === 409) await refresh();
      setPatchError(errorMessage(cause, t('保存补丁草案失败')));
    } finally {
      setBusy('');
    }
  };

  const check = async () => {
    setBusy('check'); setError(''); setCheckedRevision(''); setCheckResult('');
    try {
      const { data } = await configApi.check();
      if (data.data.hash !== diff?.candidate_info?.hash || data.data.patch_revision !== diff?.patch_revision || data.data.patch_revision !== patch?.revision) {
        setError(t('候选配置已变化，请重新拉取对比后再校验'));
        return false;
      }
      setCheckResult(translateBackend(data.message));
      setCheckedRevision(data.data.revision);
      return true;
    } catch (cause) {
      setError(errorMessage(cause, t('候选配置校验失败')));
      return false;
    } finally {
      setBusy('');
    }
  };

  const reviewForApply = async () => {
    if (patchPending && !(await check())) return;
    setConfirm(true);
  };

  const apply = async () => {
    setBusy('apply'); setError('');
    try { await configApi.apply(checkedRevision); toast.success(t('配置已校验并应用；运行中的实例已通过健康检查')); await refreshStatus(); await refresh(); }
    catch (cause) { setCheckedRevision(''); setCheckResult(''); setError(errorMessage(cause, t('应用失败，请查看恢复结果'))); }
    finally { setBusy(''); setConfirm(false); }
  };

  const restore = async () => {
    setBusy('restore');setError('');
    try {const response=await configApi.restore(restoreHash);toast.success(translateBackend(response.data.message));await useStore.getState().fetchSettings();await refreshStatus();await refresh();}
    catch(cause){setError(errorMessage(cause,t('版本恢复失败')));}
    finally{setBusy('');setRestoreHash('');}
  };
  return (
    <div className="space-y-6">
      {/* 极客头部 */}
      <div className="flex flex-col md:flex-row md:items-end justify-between gap-4 border-b border-zinc-200/80 dark:border-white/[0.08] pb-5">
        <div>
          <div className="flex items-center gap-2 mb-1.5 font-mono text-[11px] text-[#ff5722] tracking-wider uppercase font-semibold">
            <span>[ ARTIFACT // COMPILER & DIFF ]</span>
            <span className="text-zinc-400 dark:text-zinc-600">--</span>
            <span className="text-zinc-500 dark:text-zinc-400">SING-BOX JSON CONFIG</span>
          </div>
          <h1 className="text-2xl font-bold tracking-tight text-zinc-900 dark:text-white font-sans flex items-center gap-3">{t('配置审阅与发布')}</h1>
        </div>

        <div className="flex items-center gap-2 font-mono text-xs">
          <span className="px-2 py-1 rounded-[2px] bg-zinc-100 dark:bg-white/[0.04] border border-zinc-200 dark:border-white/[0.08] text-zinc-700 dark:text-zinc-300">
            ROLE: <b className="text-zinc-900 dark:text-white">{settings?.deployment_role === 'gateway' ? 'GATEWAY' : 'STANDALONE'}</b>
          </span>
          <span className="px-2 py-1 rounded-[2px] bg-zinc-100 dark:bg-white/[0.04] border border-zinc-200 dark:border-white/[0.08] text-zinc-700 dark:text-zinc-300">
            OS: <b className="text-zinc-900 dark:text-white">{platform}</b>
          </span>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-4 text-xs font-mono">
        <Link className="text-[#ff5722] hover:text-[#ff6e40] flex items-center gap-1 transition-colors" to="/configuration/import">
          <span>&rarr; {t('导入外部 sing-box JSON 配置')}</span>
        </Link>
        <span className="text-zinc-700">|</span>
        <Link className="text-zinc-400 hover:text-white transition-colors" to="/rules">{t('查看分流规则匹配优先级')}</Link>
      </div>

      <p className="text-xs font-mono text-zinc-500">
        {t('比较已加载应用的原生 JSON 配置与根据当前设置实时编译的候选配置。敏感凭据已在服务端脱敏；大配置仅展示开头片段，可下载完整脱敏内容供审阅。')}
      </p>

      {publicationPending && (
        <div role="alert" className="space-y-1 rounded-[3px] border border-amber-500/30 bg-amber-500/10 p-3.5 font-mono text-xs text-amber-800 dark:text-amber-300">
          <p className="font-semibold">{t('补丁发布尚未恢复，配置写入已暂停')}</p>
          {publicationError && <p className="whitespace-pre-wrap break-words">{t('原因：{p1}', { p1: translateBackend(publicationError) })}</p>}
          <p>{t('恢复前配置写入与开机自动恢复均已暂停。可在数据目录删除 config-patch-pending.json 并重启管理器以保留当前运行配置，或恢复发布前配置后重启管理器，让自动恢复完成。')}</p>
        </div>
      )}

      {publishedError && (
        <div role="alert" className="space-y-1 rounded-[3px] border border-rose-500/30 bg-rose-500/10 p-3.5 font-mono text-xs text-rose-700 dark:text-rose-300">
          <p className="font-semibold">{t('已发布补丁失效')}</p>
          <p className="whitespace-pre-wrap break-words">{t('原因：{p1}', { p1: translateBackend(publishedError) })}</p>
          <p>{t('后续自动应用会持续失败。请恢复被修改的节点、规则或分组，或修改补丁后重新发布；也可将草案保存为空数组 [] 并发布以移除补丁。')}</p>
        </div>
      )}

      {patch && (
        <ConfigPatchEditor
          state={patch}
          value={patchText}
          dirty={patchDirty}
          conflict={patchConflict}
          busy={busy}
          error={patchError}
          changes={patchPreview?.patch_changes ?? []}
          onChange={editPatch}
          onReset={() => {
            editPatch(null);
            if (!patchPreview) void refresh();
            else setPatchError('');
          }}
          onKeepEdits={() => setPatchInput({ text: patchText, revision: patch.revision })}
          onSave={savePatch}
        />
      )}

      {(error || (!patch && patchError)) ? (
        <div role="alert" className="p-3.5 rounded-[3px] bg-rose-500/10 border border-rose-500/30 text-rose-400 font-mono text-xs whitespace-pre-wrap">
          [ERROR] {error || patchError}
        </div>
      ) : null}

      {/* 控制操作栏 */}
      <div className="flex flex-wrap items-center gap-2.5 font-mono text-xs">
        <Button
          size="sm"
          className="rounded-[3px] font-mono text-xs border border-white/[0.1] bg-[#12141d] hover:bg-[#181c28] text-zinc-200"
          isDisabled={!!busy}
          isLoading={busy === 'preview'}
          onPress={refresh}
        >{t('重新拉取对比')}</Button>
        {!patchPending && (
          <Button
            size="sm"
            className="rounded-[3px] font-mono text-xs border border-cyan-500/30 bg-cyan-500/10 text-cyan-300 hover:bg-cyan-500/20"
            isDisabled={!!busy || !patchPreview || patchDirty}
            isLoading={busy === 'check'}
            onPress={check}
          >{t('校验候选配置语法')}</Button>
        )}
        <Button
          size="sm"
          className="rounded-[3px] font-mono text-xs bg-[#ff5722] hover:bg-[#ff6e40] text-black font-semibold uppercase tracking-wider shadow-geek-glow"
          isDisabled={!!busy || patchDirty || !canApplyHere || (patchPending ? !patchPreview : !checkedRevision)}
          isLoading={patchPending && busy === 'check'}
          onPress={reviewForApply}
        >{patchPending ? t('校验并发布补丁') : t('立即原子应用配置')}</Button>
        {gateway && !canApplyHere && (
          <Link to="/gateway" className="text-xs font-mono text-[#ff5722] hover:underline self-center ml-2">
            {t('网关模式请在「部署与设备」中安全应用')} &rarr;
          </Link>
        )}
      </div>

      {/* Diff 双栏代码编辑器视窗 */}
      {diff && (
        <div className="space-y-3 font-mono text-xs">
          <div className="flex items-center gap-2 text-zinc-400">
            <span className={`size-2 rounded-full ${diff.changed ? 'bg-amber-400' : 'bg-emerald-400'}`}></span>
            <span>{diff.changed ? t('DIFF STATUS: 存在未应用的改动 (PENDING CHANGES)') : t('DIFF STATUS: 候选配置与当前一致 (IN SYNC)')}</span>
          </div>

          <div className="grid xl:grid-cols-2 gap-4">
            {([
              { title: t('RUNNING // 当前已生效配置'), content: diff.current, badge: 'ACTIVE', source: 'current' as const, info: diff.current_info },
              { title: t('CANDIDATE // 编译后的候选草案'), content: diff.candidate, badge: 'CANDIDATE', source: 'candidate' as const, info: diff.candidate_info },
            ]).map((item) => (
              <div key={item.title} className="min-w-0 rounded-[4px] border border-white/[0.08] bg-[#07080b] overflow-hidden shadow-sm">
                <div className="h-9 px-4 border-b border-white/[0.08] bg-[#0e1017] flex items-center justify-between text-xs">
                  <span className="text-zinc-200 font-semibold">{item.title}</span>
                  <span className="text-[10px] px-1.5 py-0.5 rounded-[2px] bg-white/[0.05] border border-white/[0.08] text-[#ff5722]">
                    {item.badge}
                  </span>
                </div>
                <div className="p-4 bg-[#050608]">
                  <ConfigPreview content={item.content} info={item.info} source={item.source} patchDraft={item.source === 'candidate'} />
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* 校验结果控制台 */}
      {Boolean(checkResult) && (
        <div className="rounded-[4px] border border-emerald-500/30 bg-[#070b09] overflow-hidden font-mono text-xs">
          <div className="h-8 px-4 border-b border-emerald-500/20 bg-emerald-950/20 flex items-center justify-between text-emerald-400">
            <span>{t('// 语法与运行时依赖校验通过 (PRE-FLIGHT VALIDATION PASSED)')}</span>
            <span className="text-[10px]">OK</span>
          </div>
          <pre className="p-4 text-[11px] text-zinc-300 whitespace-pre-wrap break-all">
            {checkResult}
          </pre>
        </div>
      )}

      {/* 配置版本流水线 */}
      <div className="rounded-[4px] border border-white/[0.08] bg-[#0b0c10] overflow-hidden">
        <div className="h-9 px-4 border-b border-white/[0.08] bg-[#0e1017] flex items-center justify-between">
          <span className="font-mono text-xs text-white font-semibold">{t('// 历史快照版本 (CONFIG REVISIONS)')}</span>
        </div>
        <div className="p-4 space-y-3 font-mono text-xs">
          <p className="text-zinc-500 text-[11px]">{t('系统自动保留当前版本与上一次备份版本。若新配置出现意外，可一键校验并安全回滚。')}</p>
          <div className="space-y-2">
            {versions.map((version) => (
              <div key={version.name} className="flex flex-wrap items-center justify-between p-3 rounded-[3px] bg-[#07080b] border border-white/[0.05] gap-3">
                <div className="flex items-center gap-3">
                  <span className={`text-[10px] px-1.5 py-0.5 rounded-[2px] font-bold ${version.name === 'current' ? 'bg-emerald-500/10 text-emerald-400 border border-emerald-500/30' : 'bg-white/[0.05] text-zinc-400 border border-white/[0.08]'}`}>
                    {version.name === 'current' ? 'CURRENT' : 'PREVIOUS'}
                  </span>
                  <span className="text-zinc-300 font-semibold">{version.hash.slice(0, 12)}</span>
                  <span className="text-zinc-500 text-[11px]">{new Date(version.updated_at).toLocaleString()}</span>
                  <span className="text-zinc-600 text-[10px]">{version.bytes} bytes</span>
                </div>
                {version.name === 'previous' && (
                  <Button
                    size="sm"
                    className="rounded-[2px] font-mono text-xs bg-amber-500/10 border border-amber-500/20 text-amber-800 dark:text-amber-300 hover:bg-amber-500/20"
                    isDisabled={!!busy}
                    onPress={() => setRestoreHash(version.hash)}
                  >{t('恢复此版本')}</Button>
                )}
              </div>
            ))}
          </div>
        </div>
      </div>

      <ConfirmModal
        isOpen={!!restoreHash}
        title={t('恢复前一配置快照')}
        busy={busy === 'restore'}
        onClose={() => setRestoreHash('')}
        onConfirm={restore}
        confirmLabel={t('校验并回滚')}
      >
        <div className="space-y-3 font-mono text-xs">
          <p>{t('前一版本必须通过内核语法校验；运行中的实例会重启并做健康检查，失败自动恢复。')}</p>
          <ConfigPreview content={versions.find((v) => v.name === 'previous')?.preview || ''} info={versions.find((v) => v.name === 'previous')?.preview_info} source="previous" />
        </div>
      </ConfirmModal>

      <ConfirmModal
        isOpen={confirm}
        title={patchPending ? t('发布补丁并应用配置') : t('应用并激活候选配置')}
        busy={busy === 'apply'}
        onClose={() => setConfirm(false)}
        onConfirm={apply}
        confirmLabel={patchPending ? t('确认发布') : t('原子应用并重启')}
      >
        <p className="font-mono text-xs text-zinc-300 leading-relaxed">
          {t('服务端会重新生成并校验候选配置，备份当前配置，再原子切换并检查核心进程健康状态。正在活跃的长连接可能会短暂重置。')}
          {patchPending && t('补丁草案会随本次配置发布，并用于后续自动应用。')}
        </p>
      </ConfirmModal>
    </div>
  );
}
