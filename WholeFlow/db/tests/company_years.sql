-- Checks for migration 0010 (one company over several Tally companies).
-- Runs in one transaction that is ROLLED BACK; see stock_minimums.sql. The
-- link itself is tested through the API (internal/appapi/link_integration_test.go).

begin;

create function pg_temp.check(ok boolean, label text) returns void language plpgsql as $$
begin
  if ok is not true then raise exception 'assertion failed: %', label; end if;
end $$;

create function pg_temp.act_as(uid uuid) returns void language plpgsql as $$
begin
  perform set_config('request.jwt.claims', json_build_object('sub', uid, 'role', 'authenticated')::text, true);
  execute 'set local role authenticated';
end $$;

insert into public.businesses (id, name) values ('b0000000-0000-0000-0000-0000000000d1', 'Years Biz');
insert into auth.users (id, email) values
  ('a0000000-0000-0000-0000-0000000000d1', 'owner@years.test'),
  ('a0000000-0000-0000-0000-0000000000d2', 'staff@years.test');
insert into public.users (id, business_id, role, name) values
  ('a0000000-0000-0000-0000-0000000000d1', 'b0000000-0000-0000-0000-0000000000d1', 'OWNER', 'Owner'),
  ('a0000000-0000-0000-0000-0000000000d2', 'b0000000-0000-0000-0000-0000000000d1', 'STAFF', 'Unassigned');
insert into public.tally_companies (id, business_id, tally_company_id, company_name, period_from) values
  ('c0000000-0000-0000-0000-0000000000d1', 'b0000000-0000-0000-0000-0000000000d1', 'fy26', 'Co', '2026-04-01');
insert into public.company_books (id, business_id, company_id, tally_company_id, company_name, starts_on, ends_on) values
  ('90000000-0000-0000-0000-0000000000d1', 'b0000000-0000-0000-0000-0000000000d1', 'c0000000-0000-0000-0000-0000000000d1', 'fy25', 'Co 25', null, '2026-03-31'),
  ('90000000-0000-0000-0000-0000000000d2', 'b0000000-0000-0000-0000-0000000000d1', 'c0000000-0000-0000-0000-0000000000d1', 'fy26', 'Co 26', '2026-04-01', null);
-- Last year: opening 100, a bill of 400 on 10 March. Tally carries 500 forward.
insert into public.shops (id, business_id, company_id, tally_ledger_id, name, opening_balance_amount, opening_balance_type, receivable, prior_net, synced_at) values
  ('d0000000-0000-0000-0000-0000000000d1', 'b0000000-0000-0000-0000-0000000000d1', 'c0000000-0000-0000-0000-0000000000d1', 'l1', 'Dr shop', 500, 'DR', 500, 400, now()),
  ('d0000000-0000-0000-0000-0000000000d2', 'b0000000-0000-0000-0000-0000000000d1', 'c0000000-0000-0000-0000-0000000000d1', 'l2', 'Cr shop', 50, 'CR', -50, 0, now());
insert into public.transactions (business_id, company_id, shop_id, tally_voucher_id, tally_ledger_id, transaction_date, category, debit, amount, closed_book_id, synced_at) values
  ('b0000000-0000-0000-0000-0000000000d1', 'c0000000-0000-0000-0000-0000000000d1', 'd0000000-0000-0000-0000-0000000000d1', 'closed:v1', 'l1', '2026-03-10', 'sales', 400, 400, '90000000-0000-0000-0000-0000000000d1', now());

select pg_temp.check((select ledger_opening from public.shops where tally_ledger_id = 'l1') = 100, 'carried-forward dues are not counted twice');
select pg_temp.check((select ledger_opening from public.shops where tally_ledger_id = 'l2') = -50, 'a Cr opening is negative');

select pg_temp.act_as('a0000000-0000-0000-0000-0000000000d1');
select pg_temp.check((select count(*) from public.company_books) = 2, 'the owner sees the years');
select pg_temp.check((select overdue from public.overdue_shops('c0000000-0000-0000-0000-0000000000d1', 30, '2026-06-01')) = 500, 'overdue equals the balance, once');
select pg_temp.check((select overdue_bills from public.overdue_shops('c0000000-0000-0000-0000-0000000000d1', 30, '2026-06-01')) = 2, 'the old bill is still its own bill');
reset role;

select pg_temp.act_as('a0000000-0000-0000-0000-0000000000d2');
select pg_temp.check((select count(*) from public.company_books) = 0, 'unassigned staff see none');
reset role;

delete from public.tally_companies where id = 'c0000000-0000-0000-0000-0000000000d1';
select pg_temp.check((select count(*) from public.company_books) = 0, 'a linked company can be deleted');

rollback;
