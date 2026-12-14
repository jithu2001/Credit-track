-- WholeFlow — one company over several Tally companies (financial years).
--
-- "Split company data" in TallyPrime makes a new Tally company (a new GUID)
-- for the new financial year. The PC can link it to the company WholeFlow
-- already has (POST /pc/link, internal/appapi/link_http.go): the
-- tally_companies row, and with it staff access, sites, pins, visits and the
-- plan's company count, stays; only the Tally company behind it changes.
--
--   * company_books: the Tally companies behind a company, oldest first. No
--     rows = never linked. ends_on null = the one being synced now.
--   * transactions/purchases.closed_book_id: the row came from a Tally company
--     that is now closed. It is history: the sync neither lists nor deletes
--     it, and its Tally key is prefixed so it cannot clash with a voucher of
--     the new Tally company (a split may keep voucher GUIDs).
--   * shops.prior_net: net effect (debit - credit) of the shop's closed
--     vouchers. Tally's new opening balance already contains them, so adding
--     both would count old dues twice.
--   * shops.ledger_opening: the balance before the FIRST voucher WholeFlow
--     has: Tally's opening balance - prior_net (signed, Dr positive).
--     ledger_opening + every active voucher = the Tally balance, always.
--     Without linking it is simply Tally's opening balance.
--   * overdue_shops() ages from ledger_opening, so old bills keep their dates
--     after a rollover instead of becoming one new "opening balance".
--
-- Additive: an API that does not know these columns keeps working. Apply this
-- BEFORE deploying the API that reads them. Checks: tests/company_years.sql.

begin;

create table public.company_books (
  id                uuid primary key default gen_random_uuid(),
  business_id       uuid not null references public.businesses (id) on delete cascade,
  company_id        uuid not null references public.tally_companies (id) on delete cascade,
  tally_company_id  text not null,   -- Tally company GUID
  company_name      text not null,   -- its name in Tally when linked
  starts_on         date,            -- first day taken from it; null = its beginning
  ends_on           date,            -- last day taken from it; null = in use now
  created_at        timestamptz not null default now(),
  unique (business_id, tally_company_id)
);
create index company_books_company_idx on public.company_books (company_id);
create unique index company_books_current_idx on public.company_books (company_id) where ends_on is null;

alter table public.company_books enable row level security;
create policy company_books_read on public.company_books for select to authenticated
  using (business_id = (select public.current_business_id())
         and ((select public.is_owner()) or public.can_see_company(company_id)));
revoke all on public.company_books from anon, authenticated;
grant select on public.company_books to authenticated;
grant select, insert, update, delete on public.company_books to service_role;

alter table public.transactions add column closed_book_id uuid references public.company_books (id);
alter table public.purchases    add column closed_book_id uuid references public.company_books (id);
create index transactions_closed_book_idx on public.transactions (closed_book_id) where closed_book_id is not null;
create index purchases_closed_book_idx    on public.purchases (closed_book_id)    where closed_book_id is not null;

alter table public.shops add column prior_net numeric(14,2) not null default 0;
alter table public.shops add column ledger_opening numeric(14,2) generated always as (
  (case when opening_balance_type = 'CR' then -abs(opening_balance_amount) else abs(opening_balance_amount) end) - prior_net
) stored;

-- As in 0005_sites_visits.sql; only the opening balance differs.
create or replace function public.overdue_shops(p_company_id uuid, p_credit_days integer, p_today date)
returns table (
  shop_id           uuid,
  name              text,
  area              text,
  phone             text,
  receivable        numeric,
  overdue           numeric,
  max_days_overdue  integer,
  overdue_bills     integer,
  bills_visible     boolean,
  bills             jsonb,
  site_id           uuid,
  site_name         text
)
language plpgsql stable security definer set search_path = public, pg_temp as $$
#variable_conflict use_column
declare
  v_business uuid := public.current_business_id();
  v_start date;
  v_bills boolean;
begin
  if p_credit_days is null or p_credit_days < 0 or p_credit_days > 3650 or p_today is null then
    raise exception 'overdue_shops: credit days must be 0 to 3650 and today is required' using errcode = '22023';
  end if;
  if v_business is null
     or not exists (select 1 from public.tally_companies c where c.id = p_company_id and c.business_id = v_business)
     or not public.can_see_company(p_company_id) then
    return;
  end if;
  v_bills := public.can_see_transactions(p_company_id);

  select coalesce(
           least(c.period_from,
                 (select min(t.transaction_date) from public.transactions t
                  where t.company_id = p_company_id and t.deleted_at is null)),
           c.books_from,
           p_today)
    into v_start
  from public.tally_companies c
  where c.id = p_company_id;

  return query
  with visible as (
    select s.id, s.name, s.area, s.phone, s.receivable, s.site_id,
           s.ledger_opening as opening
    from public.shops s
    where s.company_id = p_company_id and s.business_id = v_business and s.deleted_at is null
      and public.can_see_site_shop(s.company_id, s.site_id)
  ),
  txns as (
    select t.shop_id, t.id, t.transaction_date, t.created_at, t.voucher_type, t.voucher_number, t.debit, t.credit
    from public.transactions t
    join visible v on v.id = t.shop_id
    where t.company_id = p_company_id and t.deleted_at is null
  ),
  credits as (
    select v.id as shop_id,
           greatest(-v.opening, 0) + coalesce(sum(t.credit) filter (where t.credit > 0), 0) as total
    from visible v
    left join txns t on t.shop_id = v.id
    group by v.id, v.opening
  ),
  bills as (
    select v.id as shop_id, v_start as bill_date, 0 as ord, null::timestamptz as created_at, null::uuid as txn_id,
           'Opening balance'::text as voucher, v.opening as amount
    from visible v
    where v.opening > 0
    union all
    select t.shop_id, t.transaction_date, 1, t.created_at, t.id,
           nullif(concat_ws(' · ', nullif(t.voucher_type, ''), nullif(t.voucher_number, '')), ''), t.debit
    from txns t
    where t.debit > 0
  ),
  open_bills as (
    select b.shop_id, b.bill_date, b.ord, b.created_at, b.txn_id, b.voucher, b.amount,
           least(b.amount,
                 greatest(sum(b.amount) over (partition by b.shop_id
                                              order by b.bill_date, b.ord, b.created_at nulls first, b.txn_id
                                              rows unbounded preceding) - c.total, 0)) as remaining,
           p_today - (b.bill_date + p_credit_days) as days_overdue
    from bills b
    join credits c on c.shop_id = b.shop_id
  )
  select v.id, v.name, v.area, v.phone, v.receivable,
         sum(o.remaining),
         max(o.days_overdue),
         count(*)::integer,
         v_bills,
         case when v_bills then
           jsonb_agg(jsonb_build_object(
                       'date', o.bill_date,
                       'voucher', o.voucher,
                       'amount', o.amount,
                       'remaining', o.remaining,
                       'days_overdue', o.days_overdue)
                     order by o.bill_date, o.ord, o.created_at nulls first, o.txn_id)
         end,
         v.site_id,
         st.name
  from open_bills o
  join visible v on v.id = o.shop_id
  left join public.sites st on st.id = v.site_id
  where o.remaining > 0 and o.days_overdue > 0
  group by v.id, v.name, v.area, v.phone, v.receivable, v.site_id, st.name;
end $$;

commit;
