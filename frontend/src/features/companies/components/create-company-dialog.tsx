// 职责: 新建公司对话框，只填写公司名称。
// 关联文件:
//   frontend/src/features/companies/data/companies.ts
//   frontend/src/features/companies/index.tsx
//   frontend/src/locales/en.json
//   frontend/src/locales/zh.json
// 遵循的 Rules:
//   .agents/rules/frontend-ui.md
//   .agents/rules/frontend-i18n.md
import { z } from 'zod';
import { useForm } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { IconBuilding } from '@tabler/icons-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Form, FormControl, FormField, FormItem, FormLabel, FormMessage } from '@/components/ui/form';
import { Input } from '@/components/ui/input';
import { useCreateCompany } from '../data/companies';

const formSchema = z.object({
  name: z.string().trim().min(1),
});

type CreateCompanyForm = z.infer<typeof formSchema>;

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function CreateCompanyDialog({ open, onOpenChange }: Props) {
  const { t } = useTranslation();
  const createCompany = useCreateCompany();
  const form = useForm<CreateCompanyForm>({
    resolver: zodResolver(formSchema),
    defaultValues: { name: '' },
  });

  const handleOpenChange = (nextOpen: boolean) => {
    if (!nextOpen) {
      form.reset();
    }
    onOpenChange(nextOpen);
  };

  const onSubmit = async (values: CreateCompanyForm) => {
    try {
      await createCompany.mutateAsync(values.name.trim());
      handleOpenChange(false);
    } catch {
      // The mutation already reported the error; keep the dialog open for a retry.
    }
  };

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className='sm:max-w-md'>
        <DialogHeader className='text-left'>
          <DialogTitle className='flex items-center gap-2'>
            <IconBuilding />
            {t('companies.create')}
          </DialogTitle>
          <DialogDescription>{t('companies.createDescription')}</DialogDescription>
        </DialogHeader>
        <Form {...form}>
          <form id='create-company-form' onSubmit={form.handleSubmit(onSubmit)} className='space-y-4'>
            <FormField
              control={form.control}
              name='name'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('companies.name')}</FormLabel>
                  <FormControl>
                    <Input data-testid='company-name-input' autoComplete='off' {...field} />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          </form>
        </Form>
        <DialogFooter>
          <DialogClose asChild>
            <Button variant='outline'>{t('common.buttons.cancel')}</Button>
          </DialogClose>
          <Button type='submit' form='create-company-form' data-testid='create-company-submit' disabled={createCompany.isPending}>
            {t('companies.create')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
