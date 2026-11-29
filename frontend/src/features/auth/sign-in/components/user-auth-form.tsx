import { HTMLAttributes } from 'react';
import { z } from 'zod';
import { useForm } from 'react-hook-form';
import { zodResolver } from '@hookform/resolvers/zod';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';
import { passwordSchema } from '@/lib/validation';
import { Button } from '@/components/ui/button';
import { Form, FormControl, FormField, FormItem, FormLabel, FormMessage } from '@/components/ui/form';
import { Input } from '@/components/ui/input';
import { PasswordInput } from '@/components/password-input';
import { useSignIn, useOIDCProviders, useOIDCAuthorize } from '@/features/auth/data/auth';
import { LogIn } from 'lucide-react';

type UserAuthFormProps = HTMLAttributes<HTMLFormElement> & {
  redirect?: string;
};

// Create form schema with dynamic validation messages
const createFormSchema = (t: (key: string) => string) =>
  z.object({
    email: z
      .string()
      .min(1, { message: t('auth.signIn.validation.emailRequired') })
      .pipe(z.email({ message: t('auth.signIn.validation.emailInvalid') })),
    password: passwordSchema(t),
  });

export function UserAuthForm({ className, redirect, ...props }: UserAuthFormProps) {
  const { t } = useTranslation();
  const signInMutation = useSignIn(redirect);
  const { data: oidcProviders } = useOIDCProviders();
  const oidcAuthorizeMutation = useOIDCAuthorize(redirect);

  const formSchema = createFormSchema(t);
  const form = useForm<z.infer<typeof formSchema>>({
    resolver: zodResolver(formSchema),
    defaultValues: {
      email: '',
      password: '',
    },
  });

  function onSubmit(data: z.infer<typeof formSchema>) {
    signInMutation.mutate(data);
  }

  const isPasswordLoginDisabled = oidcProviders?.some((p) => p.active && p.oidc_login_only);
  
  return (
    <Form {...form}>
      {!isPasswordLoginDisabled && (
        <form onSubmit={form.handleSubmit(onSubmit)} className={cn('grid gap-5', className)} {...props}>
          <FormField
            control={form.control}
            name='email'
            render={({ field }) => (
              <FormItem>
                <FormLabel className='text-[13px] font-semibold text-[#242b27]'>{t('auth.signIn.form.email.label')}</FormLabel>
                <FormControl>
                  <Input
                    type='email'
                    autoComplete='username'
                    placeholder={t('auth.signIn.form.email.placeholder')}
                    className='h-11 rounded-[7px] border-[#d5d8ce] !bg-white text-[15px] text-[#242b27] shadow-none transition-colors placeholder:text-[#9aa197] focus-visible:border-[#bf4826] focus-visible:ring-[3px] focus-visible:ring-[#bf4826]/15'
                    data-testid='sign-in-email'
                    {...field}
                  />
                </FormControl>
                <FormMessage className='text-[13px] text-[#b3261e]' />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='password'
            render={({ field }) => (
              <FormItem className='relative'>
                <FormLabel className='text-[13px] font-semibold text-[#242b27]'>{t('auth.signIn.form.password.label')}</FormLabel>
                <FormControl>
                  <PasswordInput
                    autoComplete='current-password'
                    placeholder={t('auth.signIn.form.password.placeholder')}
                    className='rounded-[7px] [&_button]:right-2 [&_input]:h-11 [&_input]:rounded-[7px] [&_input]:border-[#d5d8ce] [&_input]:bg-white [&_input]:pr-10 [&_input]:text-[15px] [&_input]:text-[#242b27] [&_input]:shadow-none [&_input]:placeholder:text-[#9aa197] [&_input]:focus-visible:border-[#bf4826] [&_input]:focus-visible:ring-[3px] [&_input]:focus-visible:ring-[#bf4826]/15 [&_input]:focus-visible:outline-none'
                    data-testid='sign-in-password'
                    {...field}
                  />
                </FormControl>
                <FormMessage className='text-[13px] text-[#b3261e]' />
              </FormItem>
            )}
          />

          {/* Submit Button */}
          <Button
            type='submit'
            className='mt-1 h-12 w-full rounded-[7px] bg-[#242b27] px-6 text-[14px] font-bold text-white transition-colors hover:bg-[#414c42] disabled:opacity-60'
            disabled={signInMutation.isPending}
            data-testid='sign-in-submit'
          >
            {signInMutation.isPending ? (
              <div className='flex items-center justify-center gap-2'>
                <div className='h-4 w-4 animate-spin rounded-full border-2 border-white/30 border-t-white'></div>
                {t('auth.signIn.form.signingIn')}
              </div>
            ) : (
              t('auth.signIn.form.signInButton')
            )}
          </Button>
        </form>
      )}
        
        {oidcProviders && oidcProviders.length > 0 && (
          <div className={cn(!isPasswordLoginDisabled && 'mt-6')}>
            {!isPasswordLoginDisabled && (
              <div className='relative'>
                <div className='absolute inset-0 flex items-center'>
                  <span className='w-full border-t border-[#dedfd7]' />
                </div>
                <div className='relative flex justify-start text-[13px]'>
                  <span className='bg-white pr-3 text-[#667067]'>{t('auth.signIn.oidc.divider')}</span>
                </div>
              </div>
            )}

            <div className={cn(oidcProviders.length > 0 && !isPasswordLoginDisabled && 'mt-6', 'grid gap-2')}>
              {oidcProviders.map((provider) => {
                const isInactive = provider.active === false;
                const providerId = provider.id || provider.name;
                const providerLabel = provider.display_name || provider.name;

                return (
                  <Button
                    key={providerId}
                    type='button'
                    variant='outline'
                    className={cn(
                      'h-auto w-full rounded-[7px] border-[#d5d8ce] py-3 font-semibold text-[#242b27] hover:bg-[#f6f5f0] disabled:opacity-50',
                      isInactive && 'border-2 border-destructive'
                    )}
                    style={
                      provider.button_color
                        ? {
                            backgroundColor: provider.button_color,
                            color: '#ffffff',
                            borderColor: isInactive ? 'var(--destructive)' : provider.button_color,
                          }
                        : undefined
                    }
                    disabled={oidcAuthorizeMutation.isPending}
                    onClick={() => oidcAuthorizeMutation.mutate(providerId)}
                    title={isInactive ? t('common.status.inactiveRetry') : undefined}
                  >
                    {oidcAuthorizeMutation.isPending && oidcAuthorizeMutation.variables === providerId ? (
                      <div className='mr-2 h-4 w-4 animate-spin rounded-full border-2 border-current/30 border-t-current'></div>
                    ) : provider.icon_url ? (
                      <img src={provider.icon_url} alt={providerLabel} className='mr-2 h-4 w-4 object-contain' />
                    ) : (
                      <LogIn className='mr-2 h-4 w-4' />
                    )}
                    <span className='flex min-w-0 flex-col items-center'>
                      <span className='truncate'>{providerLabel}</span>
                      {isInactive && <span className='text-xs font-medium text-current/85'>{t('common.status.inactiveRetry')}</span>}
                    </span>
                  </Button>
                );
              })}
            </div>
          </div>
        )}

    </Form>
  );
}
