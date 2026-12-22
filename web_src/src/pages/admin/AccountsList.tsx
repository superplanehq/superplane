import { Text } from "@/components/Text/text";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { useAccount } from "@/contexts/useAccount";
import { useReportPageReady } from "@/hooks/useReportPageReady";
import { showErrorToast } from "@/lib/toast";
import { Eye } from "lucide-react";
import React, { useCallback, useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router";
import { AccountRow } from "./AccountRow";
import AdminPagination from "./AdminPagination";
import AdminSearchHeader from "./AdminSearchHeader";
import ConfirmAdminDialog from "./ConfirmAdminDialog";
import { ConfirmBlockDialog } from "./ConfirmBlockDialog";
import { SortableHeader, type SortDirection } from "./SortableHeader";
import { startSupportSession, toggleAdmin, toggleBlock } from "./useAccountActions";

interface AdminAccount {
  id: string;
  name: string;
  email: string;
  installation_admin: boolean;
  blocked: boolean;
  created_at?: string;
}

type SortField = "created_at" | "name" | "email";

const PAGE_SIZE = 50;

interface AccountsTableProps {
  accounts: AdminAccount[];
  currentAccountId?: string;
  togglingAccountId: string | null;
  sortBy: SortField;
  sortDirection: SortDirection;
  onSort: (field: SortField) => void;
  onPromoteDemote: (account: AdminAccount) => void;
  onBlockUnblock: (account: AdminAccount) => void;
}

function AccountsTable({
  accounts,
  currentAccountId,
  togglingAccountId,
  sortBy,
  sortDirection,
  onSort,
  onPromoteDemote,
  onBlockUnblock,
}: AccountsTableProps) {
  return (
    <div className="bg-white rounded-md shadow-sm outline outline-slate-950/10 overflow-hidden dark:bg-gray-900 dark:outline-gray-700/70">
      <table className="w-full text-sm">
        <thead>
          <tr className="border-b border-slate-100 dark:border-gray-700/70">
            <SortableHeader
              label="Name"
              field="name"
              currentSort={sortBy}
              currentDirection={sortDirection}
              onSort={onSort}
            />
            <SortableHeader
              label="Email"
              field="email"
              currentSort={sortBy}
              currentDirection={sortDirection}
              onSort={onSort}
            />
            <th className="text-left px-4 py-2.5 text-gray-500 font-medium dark:text-gray-400">Access</th>
            <SortableHeader
              label="Created"
              field="created_at"
              currentSort={sortBy}
              currentDirection={sortDirection}
              onSort={onSort}
            />
            <th className="text-right px-4 py-2.5 text-gray-500 font-medium dark:text-gray-400">Actions</th>
          </tr>
        </thead>
        <tbody>
          {accounts.map((acc) => (
            <AccountRow
              key={acc.id}
              acc={acc}
              isSelf={acc.id === currentAccountId}
              toggling={togglingAccountId === acc.id}
              onPromoteDemote={() => onPromoteDemote(acc)}
              onBlockUnblock={() => onBlockUnblock(acc)}
              supportSessionButton={
                <Button variant="outline" size="sm" onClick={() => startSupportSession(acc.id)}>
                  <span className="flex items-center gap-1">
                    <Eye size={14} />
                    Start support session
                  </span>
                </Button>
              }
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}

interface AccountsListContentProps extends AccountsTableProps {
  loading: boolean;
  search: string;
  offset: number;
  total: number;
  onPageChange: (offset: number) => void;
}

function AccountsListContent({
  loading,
  accounts,
  search,
  offset,
  total,
  onPageChange,
  ...tableProps
}: AccountsListContentProps) {
  if (loading && accounts.length === 0) {
    return (
      <div className="flex flex-col items-center space-y-4 py-12">
        <div className="animate-spin rounded-full h-8 w-8 border-b border-gray-500 dark:border-gray-400"></div>
        <Text className="text-gray-500 dark:text-gray-400">Loading accounts...</Text>
      </div>
    );
  }

  if (accounts.length === 0) {
    return (
      <div className="text-center py-12">
        <Text className="text-gray-500 dark:text-gray-400">{search ? "No accounts match." : "No accounts found."}</Text>
      </div>
    );
  }

  return (
    <>
      <AccountsTable accounts={accounts} {...tableProps} />
      <AdminPagination offset={offset} total={total} pageSize={PAGE_SIZE} onPageChange={onPageChange} />
    </>
  );
}

function InstallationAdminFilter({ checked, onChange }: { checked: boolean; onChange: (checked: boolean) => void }) {
  return (
    <div className="flex items-center gap-2">
      <Checkbox
        id="installation-admins-only"
        checked={checked}
        onChange={(event: React.ChangeEvent<HTMLInputElement>) => onChange(event.target.checked)}
      />
      <Label htmlFor="installation-admins-only">Installation admins only</Label>
    </div>
  );
}

function requestAccounts(
  search: string,
  offset: number,
  sort: SortField,
  direction: SortDirection,
  adminsOnly: boolean,
) {
  const params = new URLSearchParams({
    limit: String(PAGE_SIZE),
    offset: String(offset),
    sort_by: sort,
    sort_direction: direction,
  });
  if (search) params.set("search", search);
  if (adminsOnly) params.set("installation_admin", "true");
  return fetch(`/admin/api/accounts?${params}`, { credentials: "include" });
}

const AccountsList: React.FC = () => {
  const { account: currentAccount } = useAccount();
  const [accounts, setAccounts] = useState<AdminAccount[]>([]);
  const [total, setTotal] = useState(0);
  const [offset, setOffset] = useState(0);
  const [params] = useSearchParams();
  const urlSearch = params.get("search") ?? "";
  const [search, setSearch] = useState(urlSearch);
  const [installationAdminsOnly, setInstallationAdminsOnly] = useState(false);
  const [loading, setLoading] = useState(true);
  const [toggling, setToggling] = useState<string | null>(null);
  const [confirmTarget, setConfirmTarget] = useState<AdminAccount | null>(null);
  const [blockTarget, setBlockTarget] = useState<AdminAccount | null>(null);
  const [sortBy, setSortBy] = useState<SortField>("created_at");
  const [sortDirection, setSortDirection] = useState<SortDirection>("desc");
  const latestRequest = useRef(0);

  const fetchAccounts = useCallback(
    async (s: string, o: number, sort: SortField, direction: SortDirection) => {
      const request = (latestRequest.current += 1);
      setLoading(true);
      try {
        const res = await requestAccounts(s, o, sort, direction, installationAdminsOnly);
        if (!res.ok) return;
        const { items, total } = await res.json();
        if (request !== latestRequest.current) return;
        setAccounts(items);
        setTotal(total);
      } catch {
        if (request === latestRequest.current) showErrorToast("Failed to load accounts");
      } finally {
        if (request === latestRequest.current) setLoading(false);
      }
    },
    [installationAdminsOnly],
  );

  useEffect(() => {
    setSearch(urlSearch);
  }, [urlSearch]);

  useEffect(() => {
    const t = setTimeout(() => {
      setOffset(0);
      fetchAccounts(search, 0, sortBy, sortDirection);
    }, 200);
    return () => {
      clearTimeout(t);
      latestRequest.current += 1;
    };
  }, [urlSearch, search, sortBy, sortDirection, fetchAccounts]);

  const onToggle = async (acc: AdminAccount) => {
    setConfirmTarget(null);
    setToggling(acc.id);
    await toggleAdmin(acc, () => {
      setOffset(0);
      fetchAccounts(search, 0, sortBy, sortDirection);
    });
    setToggling(null);
  };

  const onToggleBlock = async (acc: AdminAccount) => {
    setBlockTarget(null);
    setToggling(acc.id);
    await toggleBlock(acc, () => fetchAccounts(search, offset, sortBy, sortDirection));
    setToggling(null);
  };

  const handleSort = (field: SortField) => {
    if (field === sortBy) {
      setSortDirection((prev) => (prev === "asc" ? "desc" : "asc"));
    } else {
      setSortBy(field);
      setSortDirection(field === "name" || field === "email" ? "asc" : "desc");
    }
  };

  useReportPageReady(!loading || accounts.length > 0);

  return (
    <div>
      <ConfirmAdminDialog
        open={confirmTarget !== null}
        onClose={() => setConfirmTarget(null)}
        onConfirm={() => confirmTarget && onToggle(confirmTarget)}
        accountName={confirmTarget?.name ?? ""}
        accountEmail={confirmTarget?.email ?? ""}
        isPromoting={confirmTarget != null && !confirmTarget.installation_admin}
      />
      <ConfirmBlockDialog
        open={blockTarget !== null}
        onClose={() => setBlockTarget(null)}
        onConfirm={() => blockTarget && onToggleBlock(blockTarget)}
        accountName={blockTarget?.name ?? ""}
        accountEmail={blockTarget?.email ?? ""}
        isBlocking={blockTarget != null && !blockTarget.blocked}
      />
      <AdminSearchHeader
        title="Accounts"
        subtitle={`${total} account${total !== 1 ? "s" : ""}`}
        search={search}
        onSearchChange={setSearch}
        placeholder="Search by name or email..."
        filters={<InstallationAdminFilter checked={installationAdminsOnly} onChange={setInstallationAdminsOnly} />}
      />
      <AccountsListContent
        loading={loading}
        accounts={accounts}
        search={search}
        offset={offset}
        total={total}
        currentAccountId={currentAccount?.id}
        togglingAccountId={toggling}
        sortBy={sortBy}
        sortDirection={sortDirection}
        onSort={handleSort}
        onPromoteDemote={setConfirmTarget}
        onBlockUnblock={setBlockTarget}
        onPageChange={(nextOffset) => {
          setOffset(nextOffset);
          fetchAccounts(search, nextOffset, sortBy, sortDirection);
        }}
      />
    </div>
  );
};

export default AccountsList;
