// 职责: 为指定公司生成一次性的公司管理员邀请链接，并支持复制。
// 关联文件:
//   frontend/src/features/companies/data/companies.ts
//   frontend/src/features/companies/index.tsx
//   frontend/src/features/auth/sign-up/components/sign-up-form.tsx
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
// 注意事项:
//   链接格式必须与员工邀请一致（/sign-up?invite=<token>），注册页按 token 取回公司名。
import { useState } from 'react';
import { IconCheck, IconCopy, IconMailPlus } from '@tabler/icons-react';
import { useTranslation } from 'react-i18next';
import { toast } from 'sonner';
import { appPath } from '@/lib/app-path';
import { copyTextToClipboard } from '@/lib/clipboard';
import { Button } from '@/components/ui/button';
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { useCreateCompanyAdminInvitation, type Company } from '../data/companies';

interface Props {
  company: Company | null;
  onOpenChange: (open: boolean) => void;
}

export function CompanyAdminInviteDialog({ company, onOpenChange }: Props) {
  const { t } = useTranslation();
  const createInvitation = useCreateCompanyAdminInvitation();
  const [expiresInHours, setExpiresInHours] = useState('168');
  const [inviteLink, setInviteLink] = useState('');
  const [isCopied, setIsCopied] = useState(false);

  const handleOpenChange = (open: boolean) => {
    if (!open) {
      setInviteLink('');
      setIsCopied(false);
      setExpiresInHours('168');
    }
    onOpenChange(open);
  };

  const generate = async () => {
    if (!company) return;
    let created: { token: string };
    try {
      created = await createInvitation.mutateAsync({ companyID: company.id, expiresInHours: Number(expiresInHours) });
    } catch {
      // The mutation already reported the error.
      return;
    }
    const url = new URL(appPath('/sign-up'), window.location.origin);
    url.searchParams.set('invite', created.token);
    setInviteLink(url.toString());
    toast.success(t('users.messages.invitationCreated'));
  };

  const copyLink = async () => {
    try {
      await copyTextToClipboard(inviteLink);
      setIsCopied(true);
      toast.success(t('users.messages.invitationCopied'));
    } catch {
      toast.error(t('common.errors.internalServerError'));
    }
  };

  return (
    <Dialog open={!!company} onOpenChange={handleOpenChange}>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader className='text-left'>
          <DialogTitle className='flex items-center gap-2'>
            <IconMailPlus />
            {t('companies.inviteAdmin')}
          </DialogTitle>
          <DialogDescription>{t('companies.invite.description', { name: company?.name ?? '' })}</DialogDescription>
        </DialogHeader>
        {inviteLink ? (
          <div className='space-y-3'>
            <Label htmlFor='company-invitation-link'>{t('users.form.invitationLink')}</Label>
            <div className='flex gap-2'>
              <Input id='company-invitation-link' data-testid='company-invite-link' value={inviteLink} readOnly />
              <Button type='button' size='icon' variant='outline' onClick={copyLink} title={t('users.buttons.copyInvitationLink')}>
                {isCopied ? <IconCheck /> : <IconCopy />}
              </Button>
            </div>
            <p className='text-muted-foreground text-sm'>{t('companies.invite.singleUse')}</p>
          </div>
        ) : (
          <div className='space-y-2'>
            <Label>{t('users.form.invitationExpiry')}</Label>
            <Select value={expiresInHours} onValueChange={setExpiresInHours}>
              <SelectTrigger className='w-full'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='1'>{t('users.invitation.expiry.oneHour')}</SelectItem>
                <SelectItem value='6'>{t('users.invitation.expiry.sixHours')}</SelectItem>
                <SelectItem value='24'>{t('users.invitation.expiry.oneDay')}</SelectItem>
                <SelectItem value='168'>{t('users.invitation.expiry.sevenDays')}</SelectItem>
                <SelectItem value='0'>{t('users.invitation.expiry.never')}</SelectItem>
              </SelectContent>
            </Select>
          </div>
        )}
        <DialogFooter>
          {inviteLink ? (
            <Button type='button' onClick={() => handleOpenChange(false)}>
              {t('common.buttons.close')}
            </Button>
          ) : (
            <>
              <DialogClose asChild>
                <Button variant='outline'>{t('common.buttons.cancel')}</Button>
              </DialogClose>
              <Button type='button' data-testid='company-invite-generate' onClick={generate} disabled={createInvitation.isPending}>
                {t('users.buttons.createInvitation')}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
