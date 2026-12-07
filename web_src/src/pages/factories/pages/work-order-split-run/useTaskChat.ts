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
  factoriesUnpinTaskChatDecision,
  type FactoriesTaskChat,
} from "@/api-client";
import { factoryQueryKeys } from "@/hooks/useFactoryData";
import { invalidateFactoryWorkOrderQueries } from "@/hooks/useFactoryWebsocket";
import { getApiErrorMessage } from "@/lib/errors";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

import { parseTaskChatData } from "./taskChatModel";

const TASK_CHAT_POLL_MS = 15_000;

function mergeNewestPage(current: FactoriesTaskChat | null | undefined, newest: FactoriesTaskChat | null | undefined) {
  if (!newest) return current ?? null;
  const fresh = newest.messages ?? [];
  if (!current?.messages?.length || fresh.length === 0) return newest;
  const freshIds = new Set(fresh.map((message) => message.id).filter(Boolean));
  const oldestFresh = fresh.reduce((oldest, message) => {
    const sequence = Number(message.sequence ?? 0);
    return sequence > 0 && sequence < oldest ? sequence : oldest;
  }, Number.POSITIVE_INFINITY);
  const kept = current.messages.filter((message) => {
    const sequence = Number(message.sequence ?? 0);
    return Boolean(message.id) && !freshIds.has(message.id) && sequence > 0 && sequence < oldestFresh;
  });
  return { ...newest, messages: [...kept, ...fresh] };
}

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
    queryFn: async (): Promise<FactoriesTaskChat | null> => {
      const response = await factoriesGetTaskChat(
        withOrganizationHeader({ organizationId, path: { factoryId, workOrderId } }),
      );
      const newest = response.data?.chat ?? null;
      const current = queryClient.getQueryData<FactoriesTaskChat | null>(queryKey);
      return mergeNewestPage(current, newest);
    },
  });

  const store = (chat?: FactoriesTaskChat) => {
    if (!chat) return;
    queryClient.setQueryData(queryKey, (current: FactoriesTaskChat | null | undefined) =>
      mergeNewestPage(current, chat),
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

  const send = useMutation({
    mutationFn: async (input: { text: string; fileIds?: string[] }) => {
      const response = await factoriesSendTaskChatMessage(
        withOrganizationHeader({ organizationId, path, body: { text: input.text, fileIds: input.fileIds } }),
      );
      return response.data?.chat;
    },
    onSuccess: store,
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
  const unpin = useMutation({
    mutationFn: async (messageId: string) => {
      const response = await factoriesUnpinTaskChatDecision(
        withOrganizationHeader({ organizationId, path: { ...path, messageId }, body: {} }),
      );
      return response.data?.chat;
    },
    onSuccess: store,
  });

  const mutations = [send, answer, confirm, reject, stop, stopRun, unpin];
  const error = mutations.map((item) => item.error).find(Boolean) || query.error;
  return {
    chat: query.data ?? null,
    isLoading: query.isLoading,
    errorMessage: error ? getApiErrorMessage(error, "Could not update the chat. Try again.") : "",
    send: send.mutate,
    answer: answer.mutate,
    confirm: confirm.mutate,
    reject: reject.mutate,
    stop: stop.mutate,
    stopRun: stopRun.mutate,
    unpin: unpin.mutate,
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
