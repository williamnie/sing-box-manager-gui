import { useState } from 'react';
import { Switch } from '@nextui-org/react';
import { errorMessage, serviceApi } from '../api';
import { t, translateBackend } from '../i18n';
import type { BootRecoveryStatus } from '../store';
import { toast } from './Toast';

export function BootNotice({ status }: { status?: BootRecoveryStatus }) {
  if (status?.paused) {
    return <p className="text-xs text-amber-700 dark:text-amber-300">{t('已手动停止，开机恢复已暂停。手动启动核心成功后自动继续。')}</p>;
  }
  if (!status?.error) return null;
  return (
    <div role="alert" className="rounded-[3px] border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-800 dark:text-amber-300 whitespace-pre-wrap break-words">
      <p className="font-semibold mb-1">{status.mode === 'desktop' ? t('开机启动未完成，请检查配置并手动启动核心') : t('开机恢复未完成，请在部署页核对接管资源并手动恢复')}</p>
      {status.error.split('\n').map(translateBackend).join('\n')}
    </div>
  );
}

export default function BootRecovery({ status, disabled, gatewayActive, refresh }: {
  status: BootRecoveryStatus;
  disabled?: boolean;
  gatewayActive?: boolean;
  refresh: () => Promise<void>;
}) {
  const [saving, setSaving] = useState(false);
  const { mode, enabled } = status;
  const full = mode === 'full';
  const title = full ? t('开机自动恢复完整网关') : t('开机自动启动 sing-box 核心');
  const needsApply = full && !gatewayActive && !enabled;

  const toggle = async (value: boolean) => {
    if (mode === 'dns') return;
    setSaving(true);
    try {
      const response = await serviceApi.bootRecovery(mode, value);
      if (response.data?.data?.mode !== mode || response.data.data.enabled !== value) {
        throw new Error(t('管理器没有确认开关状态，请核对运行版本并刷新页面'));
      }
      await refresh();
    } catch (cause) {
      toast.error(errorMessage(cause));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-3 border-t border-white/[0.08] pt-4 font-mono text-xs">
      {mode === 'dns' ? (
        <p className="text-zinc-400">{t('已启用的 DNS 旁路会在主机重启且安全检查通过后自动恢复。')}</p>
      ) : (
        <div className="flex items-center justify-between gap-4">
          <div className="space-y-1">
            <p className="font-semibold text-zinc-100">{title}</p>
            <p className="text-zinc-400 leading-relaxed">
              {full ? t('主机重启后，等待网络就绪并重新预检。仅恢复上次已应用的接管和核心配置。') : t('管理器须随系统或登录启动。仅在主机重启后使用已应用的单机代理或 TUN 配置。')}
              {needsApply ? t('请先启用完整网关并启动核心') : t('开关立即保存，手动停止后暂停恢复。')}
            </p>
          </div>
          <Switch aria-label={title} size="sm" isSelected={enabled} isDisabled={saving || disabled || needsApply}
            onValueChange={toggle} classNames={{ wrapper: 'group-data-[selected=true]:bg-[#ff5722]' }} />
        </div>
      )}
      <BootNotice status={status} />
    </div>
  );
}
