// 职责: 用同一套观测短句和证据定位展示规则发现与 AI 分析。
// 关联文件:
//   frontend/src/features/round-insights/data/ai-advice.ts
//   frontend/src/features/round-insights/data/ai-advice-model.ts
//   frontend/src/features/round-insights/data/attribution-facts.ts
//   frontend/src/features/round-insights/components/token-attribution.tsx
//   frontend/src/stores/companyStore.ts
//   frontend/src/locales/zh-CN/roundInsights.json
//   frontend/src/locales/en/roundInsights.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   AI 内容和名称一律作为纯文本渲染，不解析 Markdown、HTML 或链接；界面不出现模型名、地址或提示词。
//   规则发现不依赖 AI，AI 不可用或被禁用时仍然显示；disabled 时只有本公司的公司管理员看到设置入口，其他人不显示卡片。
import { useState } from 'react';
import { Link } from '@tanstack/react-router';
import type { TFunction } from 'i18next';
import { ArrowUpRight, Sparkles } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useIsCompanyAdmin } from '@/stores/companyStore';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Skeleton } from '@/components/ui/skeleton';
import { adviceLanguage, type AdviceItem } from '../data/ai-advice-model';
import { useRoundAIAdvice, type AdviceScope } from '../data/ai-advice';
import { canLocate, evidenceRow, stepSpan, type FactFinding, type FactObservation } from '../data/attribution-facts';
import type { TokenAttributionRow } from '../data/token-attribution';
import { num } from './context-window-chart';

type Locate = (row: TokenAttributionRow) => void;
const prefix = 'roundInsights.advice';
const VISIBLE_RULES = 5;

function EvidenceButton({ evidence, onLocate }: { evidence: FactObservation; onLocate: Locate }) {
  const { t } = useTranslation();
  if (!canLocate(evidence)) return null;
  const span = stepSpan(evidence.step, evidence.toStep);
  return (
    <Button
      type='button'
      size='sm'
      variant='link'
      data-attribution-locate=''
      data-advice-evidence=''
      className='h-auto max-w-full px-0 py-1 text-xs whitespace-normal'
      onClick={() => onLocate(evidenceRow(evidence))}
    >
      {span ? t(`${prefix}.evidenceRange`, span) : t(`${prefix}.evidence`, { step: evidence.step })}
      <ArrowUpRight className='size-3.5' />
    </Button>
  );
}

// Cache causes and timeline markers are internal codes, not user-visible tool or file names.
function observationLabel(t: TFunction, f: FactObservation) {
  if (!f.label || ['cache', 'context', 'growth', 'unused', 'explore', 'slow'].includes(f.kind)) return '';
  if (['history_rewritten', 'exploration', 'slow_step', 'context_size', 'cache_break', 'unused_definitions'].includes(f.label)) return '';
  if (f.kind === 'block' && /^[a-z_]+$/.test(f.label)) {
    return t(`roundInsights.context.kind.${f.label}`, { defaultValue: f.label });
  }
  return f.label;
}

function observation(t: TFunction, f: FactObservation) {
  const kind = f.kind === 'retry' ? 'failed' : f.kind;
  const value = kind === 'context' ? f.peakTokens : ['block', 'cache', 'growth', 'result'].includes(kind) ? f.observedTokens : f.count;
  const parts = [observationLabel(t, f)];
  if (kind !== 'other') {
    parts.push(t(`${prefix}.${value ? 'observed' : 'signal'}.${kind}`, { value: num(value) }));
    if (kind === 'block' && f.count) parts.push(t(`${prefix}.observed.carried`, { value: num(f.count) }));
  }
  return parts.filter(Boolean).join(' · ') || t(`${prefix}.signal.other`);
}

function Evidence({ fact, onLocate }: { fact: FactObservation; onLocate: Locate }) {
  const { t } = useTranslation();
  return (
    <div className='flex flex-wrap items-center gap-x-3 gap-y-0.5'>
      <span className='min-w-0 [overflow-wrap:anywhere]' data-observation={fact.kind}>
        {observation(t, fact)}
      </span>
      <EvidenceButton evidence={fact} onLocate={onLocate} />
    </div>
  );
}

export function RuleFindings({ findings, onLocate }: { findings: FactFinding[]; onLocate: Locate }) {
  const { t } = useTranslation();
  const [all, setAll] = useState(false);
  const shown = all ? findings : findings.slice(0, VISIBLE_RULES);
  return (
    <div className='space-y-1' data-testid='rule-findings'>
      <h4 className='text-sm font-medium'>{t(`${prefix}.rules.title`)}</h4>
      <p className='text-muted-foreground text-xs'>{t(`${prefix}.rules.note`)}</p>
      {findings.length ? (
        <ul className='divide-y text-sm leading-relaxed' data-attribution-findings=''>
          {shown.map((f) => (
            <li key={f.id} className='py-2' data-finding={f.kind} data-finding-id={f.id}>
              <Evidence fact={f} onLocate={onLocate} />
            </li>
          ))}
        </ul>
      ) : (
        <p className='text-sm'>{t('roundInsights.attribution.tip.none')}</p>
      )}
      {findings.length > VISIBLE_RULES && (
        <Button type='button' variant='ghost' size='sm' data-rules-toggle='' onClick={() => setAll(!all)}>
          {t(`${prefix}.rules.${all ? 'less' : 'more'}`, { count: findings.length })}
        </Button>
      )}
    </div>
  );
}

function Item({ item, onLocate }: { item: AdviceItem; onLocate: Locate }) {
  const { t } = useTranslation();
  return (
    <li className='space-y-1.5 py-3' data-ai-item={item.id}>
      <div className='flex flex-wrap items-center gap-2'>
        <span className='min-w-0 font-medium [overflow-wrap:anywhere]'>{item.title}</span>
        {item.confidence && (
          <span className='text-muted-foreground text-xs'>{t(`${prefix}.confidence`, { level: t(`${prefix}.level.${item.confidence}`) })}</span>
        )}
      </div>
      {item.why && (
        <p className='text-sm [overflow-wrap:anywhere] whitespace-pre-wrap'>
          <span className='text-muted-foreground'>{t(`${prefix}.why`)}</span> {item.why}
        </p>
      )}
      {item.action && (
        <p className='text-sm [overflow-wrap:anywhere] whitespace-pre-wrap'>
          <span className='text-muted-foreground'>{t(`${prefix}.action`)}</span> {item.action}
        </p>
      )}
      <div className='space-y-0.5 text-xs'>
        {item.evidence.map((e, i) => (
          <Evidence key={`${e.roundID}:${e.step}:${e.position}:${i}`} fact={e} onLocate={onLocate} />
        ))}
      </div>
    </li>
  );
}

/** The AI analysis card. When the company has not enabled it, only its admin sees a link to the settings. */
export function AIAnalysis({ scope, enabled, onLocate }: { scope: AdviceScope; enabled: boolean; onLocate: Locate }) {
  const { t, i18n } = useTranslation();
  const { view } = useRoundAIAdvice(scope, adviceLanguage(i18n.language), enabled);
  const canConfigure = useIsCompanyAdmin();
  if (view.kind === 'hidden' || (view.kind === 'disabled' && !canConfigure)) return null;
  return (
    <section className='bg-muted/30 space-y-2 rounded-lg border p-3' data-testid='ai-analysis' data-ai-state={view.kind}>
      <div className='flex flex-wrap items-center gap-2'>
        <h4 className='flex items-center gap-1.5 text-sm font-medium'>
          <Sparkles className='size-4 text-violet-600 dark:text-violet-400' />
          {t(`${prefix}.title`)}
        </h4>
        {view.kind === 'ready' && view.stale && (
          <Badge variant='outline' data-ai-badge='stale'>
            {t(`${prefix}.${view.timedOut ? 'staleTimeout' : 'stale'}`)}
          </Badge>
        )}
        {view.kind === 'ready' && view.trimmed && (
          <Badge variant='outline' data-ai-badge='trimmed'>
            {t(`${prefix}.trimmed`)}
          </Badge>
        )}
      </div>
      {view.kind === 'pending' && (
        <div role='status' className='space-y-2'>
          <p className='text-muted-foreground text-sm'>{t(`${prefix}.pending`)}</p>
          <Skeleton className='h-4 w-3/4' />
          <Skeleton className='h-4 w-1/2' />
        </div>
      )}
      {view.kind === 'disabled' && (
        <p className='text-muted-foreground text-sm' data-ai-note='disabled'>
          {t(`${prefix}.disabled`)}{' '}
          <Link to='/token-diagnosis-settings' className='text-primary underline underline-offset-4'>
            {t(`${prefix}.openSettings`)}
          </Link>
        </p>
      )}
      {view.kind === 'note' && (
        <p className='text-muted-foreground text-sm' data-ai-note={view.note}>
          {t(`${prefix}.note.${view.note}`)}
        </p>
      )}
      {view.kind === 'failed' && (
        <p className='text-muted-foreground text-sm' data-ai-note='failed'>
          {t(`${prefix}.failed`)}
        </p>
      )}
      {view.kind === 'ready' && (
        <>
          {view.summary && (
            <p className='text-sm leading-relaxed [overflow-wrap:anywhere] whitespace-pre-wrap' data-ai-summary=''>
              {view.summary}
            </p>
          )}
          {view.items.length > 0 && (
            <ol className='divide-y'>
              {view.items.map((item) => (
                <Item key={item.id} item={item} onLocate={onLocate} />
              ))}
            </ol>
          )}
          <p className='text-muted-foreground text-xs'>{t(`${prefix}.disclaimer`)}</p>
        </>
      )}
    </section>
  );
}
