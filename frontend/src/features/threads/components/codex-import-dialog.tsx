// 职责: 预览目录及多文件 Codex JSONL、按来源确认批量导入并分页查看个人历史消息。
// 关联文件:
//   frontend/src/features/threads/index.tsx
//   frontend/src/lib/api-client.ts
//   frontend/src/locales/en/codexArchive.json
//   frontend/src/locales/zh-CN/codexArchive.json
// 注意事项: 不回放模型请求；日志按纯文本显示，不执行 HTML、工具或日志内指令。
import { useRef, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { useSelectedProjectId } from '@/stores/projectStore';
import { apiRequest } from '@/lib/api-client';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogDescription, DialogTrigger } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Checkbox } from '@/components/ui/checkbox';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Table, TableHeader, TableBody, TableRow, TableHead, TableCell } from '@/components/ui/table';

type Conversation = { id: string; title?: string; message_count: number; last_message_at: string; metadata?: { session_category?: string; test_data?: boolean } };
type Preview = { provider: string; session_id: string; title: string; category: string; originator: string; message_count: number; existing: number; added: number; status: string };
type Candidate = { file: File; path: string; preview?: Preview; error?: string; checked: boolean; result?: ImportResult; outcome?: string };
const CATEGORIES = ['all', 'desktop', 'interactive', 'exec', 'other', 'unknown'];
const MAX_FILES = 2000;
type Message = { id: string; role: string; content_text: string; content: unknown; created_at: string };
type ImportResult = { conversation_id: string; added: number; existing: number; ignored_records: number };
const MAX_BYTES = 16 * 1024 * 1024;

export function CodexImportDialog({ initialConversationId }: { initialConversationId?: string }) {
  const { t } = useTranslation();
  const projectId = useSelectedProjectId();
  const [open, setOpen] = useState(false);
  const [selected, setSelected] = useState(initialConversationId || '');
  const [offset, setOffset] = useState(0);
  const [messageOffset, setMessageOffset] = useState(0);
  const [busy, setBusy] = useState(false);
  const [candidates, setCandidates] = useState<Candidate[]>([]);
  const [category, setCategory] = useState('all');
  const [archiveCategory, setArchiveCategory] = useState('all');
  const [includeTests, setIncludeTests] = useState(false);
  const [progress, setProgress] = useState('');
  const cancel = useRef(false);
  const directoryInput = useRef<HTMLInputElement>(null);
  const visible = candidates.filter((c) => category === 'all' || c.preview?.category === category);
  const queryClient = useQueryClient();
  const headers = { 'X-Project-ID': projectId || '' };
  const conversations = useQuery({
    queryKey: ['codex-imports', projectId, offset, archiveCategory, includeTests],
    enabled: open && !!projectId,
    queryFn: () => apiRequest<{ items: Conversation[] }>(`/admin/codex/imported-sessions?offset=${offset}&category=${archiveCategory}&include_tests=${includeTests}`, { requireAuth: true, headers }),
  });
  const messages = useQuery({
    queryKey: ['codex-import-messages', projectId, selected, messageOffset],
    enabled: open && !!projectId && !!selected,
    queryFn: () =>
      apiRequest<{ items: Message[] }>(`/admin/codex/imported-sessions/${selected}/messages?offset=${messageOffset}`, {
        requireAuth: true,
        headers,
      }),
  });
  const error = conversations.error || messages.error;
  async function scan(files: File[]) {
    if (!projectId || busy) return;
    const jsonl = files.filter((f) => f.name.toLowerCase().endsWith('.jsonl'));
    if (jsonl.length > MAX_FILES) { toast.error(t('codexArchive.tooMany')); return; }
    cancel.current = false;
    setBusy(true);
    setCandidates([]);
    const rows: Candidate[] = [];
    for (const file of jsonl) {
      if (cancel.current) break;
      const row: Candidate = { file, path: file.webkitRelativePath || file.name, checked: false };
      setProgress(`${rows.length + 1} / ${jsonl.length}`);
      try {
        if (!file.size || file.size > MAX_BYTES) throw new Error(t('codexArchive.sizeError'));
        row.preview = await apiRequest<Preview>('/admin/codex/session-preview', {
          method: 'POST', requireAuth: true,
          headers: { ...headers, 'Content-Type': 'application/x-ndjson' }, rawBody: await file.text(),
        });
        // Default to known interactive origins, never silently import execution logs.
        row.checked = ['desktop', 'interactive'].includes(row.preview.category) && row.preview.status !== 'conflict';
      } catch (e) { row.error = e instanceof Error ? e.message : t('codexArchive.failed'); }
      rows.push(row);
      setCandidates([...rows]);
    }
    setProgress('');
    setBusy(false);
  }
  async function importSelected() {
    if (!projectId || busy) return;
    cancel.current = false;
    setBusy(true);
    const chosen = new Set(visible.filter((c) => c.checked && c.preview && c.preview.status !== 'conflict' && !c.result));
    const rows = [...candidates];
    let completed = 0;
    try {
      for (let i = 0; i < rows.length; i++) {
        const row = rows[i];
        if (!chosen.has(row)) continue;
        if (cancel.current) break;
        setProgress(`${++completed} / ${chosen.size}`);
        try {
          const result = await apiRequest<ImportResult>('/admin/codex/session-import', {
            method: 'POST', requireAuth: true,
            headers: { ...headers, 'Content-Type': 'application/x-ndjson' }, rawBody: await row.file.text(),
          });
          rows[i] = { ...row, result, outcome: undefined, checked: false };
          setSelected(result.conversation_id);
        } catch (e) { rows[i] = { ...row, outcome: e instanceof Error ? e.message : t('codexArchive.failed') }; }
        setCandidates([...rows]);
      }
      setOffset(0); setMessageOffset(0);
      await queryClient.invalidateQueries({ queryKey: ['codex-imports', projectId] });
      await queryClient.invalidateQueries({ queryKey: ['codex-import-messages', projectId] });
    } finally { setProgress(''); setBusy(false); }
  }
  return (
    <Dialog
      open={open}
      onOpenChange={(value) => {
        if (busy && !value) return;
        setOpen(value);
        if (value && initialConversationId) {
          setSelected(initialConversationId);
          setMessageOffset(0);
        }
        if (!value) {
          setSelected('');
          setMessageOffset(0);
        }
      }}
    >
      <DialogTrigger asChild>
        <Button variant='outline' disabled={!projectId}>
          {t(initialConversationId ? 'threads.actions.viewDetails' : 'codexArchive.title')}
        </Button>
      </DialogTrigger>
      <DialogContent className='max-h-[90vh] overflow-y-auto sm:max-w-5xl'>
        <DialogHeader>
          <DialogTitle>{t('codexArchive.title')}</DialogTitle>
          <DialogDescription>{t('codexArchive.description')}</DialogDescription>
        </DialogHeader>
        <p className='text-muted-foreground text-sm'>{t('codexArchive.privacy')}</p>
        <div className='space-y-2 rounded-md border p-3'>
          <label className='text-sm'>{t('codexArchive.upload')}</label>
          <Input type='file' multiple accept='.jsonl,application/x-ndjson' aria-label={t('codexArchive.upload')} disabled={busy}
            onChange={(event) => { void scan(Array.from(event.target.files || [])); event.target.value = ''; }} />
          <Input ref={directoryInput} type='file' multiple {...{ webkitdirectory: '', directory: '' }} className='hidden' data-testid='codex-directory-input' disabled={busy}
            onChange={(event) => { void scan(Array.from(event.target.files || [])); event.target.value = ''; }} />
          <Button variant='outline' disabled={busy} onClick={() => directoryInput.current?.click()}>{t('codexArchive.directory')}</Button>
          <p className='text-muted-foreground text-xs'>{t('codexArchive.previewNote')}</p>
          {busy && <div role='status'>{t('codexArchive.processing')} {progress} <Button variant='outline' onClick={() => { cancel.current = true; }}>{t('codexArchive.stop')}</Button></div>}
          {candidates.length > 0 && <>
            <div className='flex flex-wrap items-center gap-2'>
              <span>{t('codexArchive.previewCount', { count: candidates.length })}</span>
              <Select disabled={busy} value={category} onValueChange={setCategory}>
                <SelectTrigger aria-label={t('codexArchive.filter')} className='w-56'><SelectValue /></SelectTrigger>
                <SelectContent>{CATEGORIES.map((c) => <SelectItem key={c} value={c}>{t(`codexArchive.category_${c}`)} ({c === 'all' ? candidates.length : candidates.filter((r) => r.preview?.category === c).length})</SelectItem>)}</SelectContent>
              </Select>
              <Button variant='outline' disabled={busy} onClick={() => { const shown = new Set(visible); setCandidates(candidates.map((r) => shown.has(r) && r.preview && r.preview.status !== 'conflict' && !r.result ? { ...r, checked: true } : r)); }}>{t('codexArchive.selectVisible')}</Button>
              <Button variant='outline' disabled={busy} onClick={() => setCandidates(candidates.map((r) => ({ ...r, checked: false })))}>{t('codexArchive.clearSelection')}</Button>
              <Button disabled={busy || !visible.some((r) => r.checked && !r.result)} onClick={() => void importSelected()}>{t('codexArchive.confirmImport', { count: visible.filter((r) => r.checked && !r.result).length })}</Button>
            </div>
            <div className='max-h-72 overflow-auto'>
              <Table className='w-full text-left text-xs' data-testid='codex-preview-table'>
                <TableHeader><TableRow>{['selection', 'fileSession', 'origin', 'previewStatus'].map((key) => <TableHead className='p-2' key={key}>{t(`codexArchive.${key}`)}</TableHead>)}</TableRow></TableHeader>
                <TableBody>{visible.map((row) => <TableRow key={row.path} className='border-t'>
                  <TableCell className='p-2'><Checkbox aria-label={row.path} disabled={busy || !row.preview || row.preview.status === 'conflict' || !!row.result} checked={row.checked} onCheckedChange={(value) => setCandidates(candidates.map((r) => r === row ? { ...r, checked: value === true } : r))} /></TableCell>
                  <TableCell className='max-w-80 p-2 break-words'><div>{row.preview?.title}</div><div className='text-muted-foreground'>{row.path}</div><div className='font-mono'>{row.preview?.session_id}</div></TableCell>
                  <TableCell className='p-2'>{row.preview && <><div>{row.preview.provider === 'claude_code' ? 'Claude Code' : 'Codex'}</div>{t(`codexArchive.category_${row.preview.category}`)}<div>{row.preview.originator}</div></>}</TableCell>
                  <TableCell className='p-2'>{row.result ? t('codexArchive.result', { added: row.result.added, existing: row.result.existing, ignored: row.result.ignored_records }) : row.error || row.outcome || (row.preview && <>{t(`codexArchive.status_${row.preview.status}`)}<div>{t('codexArchive.previewMessages', { count: row.preview.message_count, added: row.preview.added })}</div></>)}</TableCell>
                </TableRow>)}</TableBody>
              </Table>
            </div>
          </>}
        </div>
        {error && (
          <p role='alert' className='text-destructive'>
            {error.message}
          </p>
        )}
        <div className='grid gap-4 md:grid-cols-[260px_1fr]'>
          <section className='space-y-2'>
            <h3 className='font-medium'>{t('codexArchive.sessions')}</h3>
            <Select value={archiveCategory} onValueChange={(value) => { setArchiveCategory(value); setOffset(0); }}>
              <SelectTrigger aria-label={t('codexArchive.archiveFilter')}><SelectValue /></SelectTrigger>
              <SelectContent>{CATEGORIES.map((c) => <SelectItem key={c} value={c}>{t(`codexArchive.category_${c}`)}</SelectItem>)}</SelectContent>
            </Select>
            <label className='flex items-center gap-2 text-xs'><Checkbox checked={includeTests} onCheckedChange={(value) => { setIncludeTests(value === true); setOffset(0); }} />{t('codexArchive.includeTests')}</label>
            {conversations.isLoading && <p>{t('codexArchive.loading')}</p>}
            {conversations.data?.items.length === 0 && <p>{t('codexArchive.empty')}</p>}
            {conversations.data?.items.map((c) => (
              <Button
                key={c.id}
                variant={selected === c.id ? 'secondary' : 'ghost'}
                className='h-auto w-full justify-start text-left whitespace-normal'
                onClick={() => {
                  setSelected(c.id);
                  setMessageOffset(0);
                }}
              >
                <span>{c.title || c.id} ({c.message_count})<span className='text-muted-foreground block text-xs'>{t(`codexArchive.category_${c.metadata?.session_category || 'unknown'}`)} {c.metadata?.test_data && t('codexArchive.testData')}</span></span>
              </Button>
            ))}
            <div className='flex gap-2'>
              <Button
                variant='outline'
                disabled={offset === 0 || conversations.isFetching}
                onClick={() => setOffset(Math.max(0, offset - 50))}
              >
                {t('codexArchive.previous')}
              </Button>
              <Button
                variant='outline'
                disabled={conversations.data?.items.length !== 50 || conversations.isFetching}
                onClick={() => setOffset(offset + 50)}
              >
                {t('codexArchive.next')}
              </Button>
            </div>
          </section>
          <section className='min-w-0 space-y-3'>
            {messages.isLoading && selected && <p>{t('codexArchive.loading')}</p>}
            {messages.data?.items.map((m) => (
              <article key={m.id} className='rounded-md border p-3'>
                <div className='text-muted-foreground mb-2 text-xs'>
                  {m.role} · {new Date(m.created_at).toLocaleString()}
                </div>
                <pre className='max-h-96 overflow-auto text-sm break-words whitespace-pre-wrap'>
                  {m.content_text || JSON.stringify(m.content, null, 2)}
                </pre>
                <details className='mt-2 text-sm'>
                  <summary className='text-muted-foreground cursor-pointer'>{t('codexArchive.structured')}</summary>
                  <pre className='max-h-96 overflow-auto break-words whitespace-pre-wrap'>{JSON.stringify(m.content, null, 2)}</pre>
                </details>
              </article>
            ))}
            {selected && (
              <div className='flex gap-2'>
                <Button
                  variant='outline'
                  disabled={messageOffset === 0 || messages.isFetching}
                  onClick={() => setMessageOffset(Math.max(0, messageOffset - 100))}
                >
                  {t('codexArchive.previous')}
                </Button>
                <Button
                  variant='outline'
                  disabled={messages.data?.items.length !== 100 || messages.isFetching}
                  onClick={() => setMessageOffset(messageOffset + 100)}
                >
                  {t('codexArchive.next')}
                </Button>
              </div>
            )}
          </section>
        </div>
      </DialogContent>
    </Dialog>
  );
}
