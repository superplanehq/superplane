import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";

import {
  canvasesCancelRun,
  factoriesAnswerTaskChatQuestion,
  factoriesConfirmTaskChatAction,
  factoriesGetTaskChat,
  factoriesRejectTaskChatAction,
  factoriesSendTaskChatMessage,
  factoriesStopTaskChatAssistant,
  type FactoriesTaskChat,
} from "@/api-client";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import { invalidateFactoryWorkOrderQueries } from "@/hooks/useFactoryWebsocket";
import { getApiErrorMessage } from "@/lib/errors";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

import { mergeNewestTaskChatPage, parseTaskChatData, taskChatCardCanChange } from "./taskChatModel";

const TASK_CHAT_POLL_MS = 15_000;
const pendingRetryAttempts = new Map<string, string>();

function prependOlderMessages(
  current: FactoriesTaskChat | null | undefined,
  older: FactoriesTaskChat | null | undefined,
) {
  const olderMessages = older?.messages ?? [];
  if (!current) return older ?? null;
  const seen = new Set((current.messages ?? []).map((message) => message.id));
  const prefix = olderMessages.filter((message) => message.id && !seen.has(message.id));
  return { ...current, messages: [...prefix, ...(current.messages ?? [])] };
}

function useTaskChatMutations({
  organizationId,
  path,
  store,
}: {
  organizationId: string;
  path: { factoryId: string; workOrderId: string };
  store: (chat?: FactoriesTaskChat) => Promise<void>;
}) {
  const retryAttemptKey = (runId: string) => JSON.stringify([organizationId, path.factoryId, path.workOrderId, runId]);
  const send = useMutation({
    mutationFn: async (input: { text?: string; fileIds?: string[]; retryRunId?: string; retryAttemptId?: string }) => {
      const response = await factoriesSendTaskChatMessage(
        withOrganizationHeader({ organizationId, path, body: input }),
      );
      return response.data?.chat;
    },
    onSuccess: (chat, input) => {
      if (chat && input.retryRunId) {
        const key = retryAttemptKey(input.retryRunId);
        if (pendingRetryAttempts.get(key) === input.retryAttemptId) pendingRetryAttempts.delete(key);
      }
      return store(chat);
    },
  });
  const answer = useMutation({
    mutationFn: async (input: { messageId: string; option: string; questionIndex: number }) => {
      const response = await factoriesAnswerTaskChatQuestion(
        withOrganizationHeader({
          organizationId,
          path: { ...path, messageId: input.messageId },
          body: { option: input.option, questionIndex: input.questionIndex },
        }),
      );
      return response.data?.chat;
    },
    onSuccess: store,
  });
  const confirm = useMutation({
    mutationFn: async (input: { messageId: string; choice?: string }) => {
      const response = await factoriesConfirmTaskChatAction(
        withOrganizationHeader({
          organizationId,
          path: { ...path, messageId: input.messageId },
          body: { choice: input.choice },
        }),
      );
      return response.data?.chat;
    },
    onSuccess: store,
  });
  const reject = useMutation({
    mutationFn: async (messageId: string) => {
      const response = await factoriesRejectTaskChatAction(
        withOrganizationHeader({ organizationId, path: { ...path, messageId }, body: {} }),
      );
      return response.data?.chat;
    },
    onSuccess: store,
  });
  const stop = useMutation({
    mutationFn: async () => {
      const response = await factoriesStopTaskChatAssistant(withOrganizationHeader({ organizationId, path, body: {} }));
      return response.data?.chat;
    },
    onSuccess: store,
  });
  const retryRun = (runId: string) => {
    const key = retryAttemptKey(runId);
    const retryAttemptId = pendingRetryAttempts.get(key) ?? crypto.randomUUID();
    pendingRetryAttempts.set(key, retryAttemptId);
    send.mutate({ retryRunId: runId, retryAttemptId });
  };
  return { send, answer, confirm, reject, stop, retryRun };
}

type TaskChatArgs = {
  organizationId: string;
  factoryId: string;
  workOrderId: string;
  enabled?: boolean;
};

export function useTaskChat({ organizationId, factoryId, workOrderId, enabled = true }: TaskChatArgs) {
  const queryClient = useQueryClient();
  const queryKey = factoryQueryKeys.taskChat(organizationId, factoryId, workOrderId);
  const ready = Boolean(enabled && organizationId && factoryId && workOrderId);
  const query = useQuery({
    queryKey,
    enabled: ready,
    staleTime: 0,
    retry: false,
    refetchInterval: TASK_CHAT_POLL_MS,
    queryFn: async ({ signal }): Promise<FactoriesTaskChat | null> => {
      const cached = queryClient.getQueryData<FactoriesTaskChat | null>(queryKey);
      const refreshMessageIds = (cached?.messages ?? []).flatMap((message) =>
        message.id && taskChatCardCanChange(message) ? [message.id] : [],
      );
      const response = await factoriesGetTaskChat(
        withOrganizationHeader({
          organizationId,
          path: { factoryId, workOrderId },
          query: { refreshMessageIds },
          signal,
        }),
      );
      const newest = response.data?.chat ?? null;
      const current = queryClient.getQueryData<FactoriesTaskChat | null>(queryKey);
      return mergeNewestTaskChatPage(current, newest);
    },
  });

  const store = async (chat?: FactoriesTaskChat) => {
    if (!chat) return;
    await queryClient.cancelQueries({ queryKey, exact: true });
    queryClient.setQueryData(queryKey, (current: FactoriesTaskChat | null | undefined) =>
      mergeNewestTaskChatPage(current, chat),
    );
  };
  const path = { factoryId, workOrderId };
  const [loadingOlder, setLoadingOlder] = useState(false);
  const oldestSequence = Number(query.data?.messages?.[0]?.sequence ?? 0);

  const loadOlder = async () => {
    if (!ready || oldestSequence <= 1 || loadingOlder) return;
    setLoadingOlder(true);
    try {
      const response = await factoriesGetTaskChat(
        withOrganizationHeader({
          organizationId,
          path,
          query: { beforeSequence: String(oldestSequence) },
        }),
      );
      queryClient.setQueryData(queryKey, (current: FactoriesTaskChat | null | undefined) =>
        prependOlderMessages(current, response.data?.chat),
      );
    } finally {
      setLoadingOlder(false);
    }
  };

  const chatMutations = useTaskChatMutations({ organizationId, path, store });
  const { send, answer, confirm, reject, stop } = chatMutations;
  const stopRun = useMutation({
    mutationFn: async (input: { messageId: string; canvasId: string; runId: string }) => {
      await canvasesCancelRun(
        withOrganizationHeader({
          organizationId,
          path: { canvasId: input.canvasId, runId: input.runId },
        }),
      );
      return input;
    },
    onSuccess: async (input) => {
      queryClient.setQueryData(queryKey, (current: FactoriesTaskChat | null | undefined) =>
        stopTaskChatAction(current, input.messageId),
      );
      await queryClient.invalidateQueries({ queryKey: ["canvases"] });
      invalidateFactoryWorkOrderQueries(queryClient, organizationId, factoryId, workOrderId);
    },
  });

  const mutations = [send, answer, confirm, reject, stop, stopRun];
  const error = mutations.map((item) => item.error).find(Boolean) || query.error;
  return {
    chat: query.data ?? null,
    isLoading: query.isLoading,
    errorMessage: error ? getApiErrorMessage(error, "Could not update the chat. Try again.") : "",
    send: send.mutate,
    retryRun: chatMutations.retryRun,
    answer: answer.mutate,
    confirm: confirm.mutate,
    reject: reject.mutate,
    stop: stop.mutate,
    stopRun: stopRun.mutate,
    loadOlder,
    canLoadOlder: oldestSequence > 1,
    loadingOlder,
    busy: mutations.some((item) => item.isPending) || loadingOlder,
  };
}

function stopTaskChatAction(chat: FactoriesTaskChat | null | undefined, messageId: string) {
  if (!chat) return chat;
  return {
    ...chat,
    messages: (chat.messages ?? []).map((message) => {
      if (message.id !== messageId) return message;
      const data = parseTaskChatData(message.dataJson);
      return { ...message, dataJson: JSON.stringify({ ...data, state: "cancelled" }) };
    }),
  };
}
