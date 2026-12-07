import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import {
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
import { getApiErrorMessage } from "@/lib/errors";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";

const TASK_CHAT_POLL_MS = 15_000;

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
      return response.data?.chat ?? null;
    },
  });

  const store = (chat?: FactoriesTaskChat) => {
    if (chat) queryClient.setQueryData(queryKey, chat);
  };
  const path = { factoryId, workOrderId };

  const send = useMutation({
    mutationFn: async (text: string) => {
      const response = await factoriesSendTaskChatMessage(
        withOrganizationHeader({ organizationId, path, body: { text } }),
      );
      return response.data?.chat;
    },
    onSuccess: store,
  });
  const answer = useMutation({
    mutationFn: async (input: { messageId: string; option: string }) => {
      const response = await factoriesAnswerTaskChatQuestion(
        withOrganizationHeader({
          organizationId,
          path: { ...path, messageId: input.messageId },
          body: { option: input.option },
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
  const unpin = useMutation({
    mutationFn: async (messageId: string) => {
      const response = await factoriesUnpinTaskChatDecision(
        withOrganizationHeader({ organizationId, path: { ...path, messageId }, body: {} }),
      );
      return response.data?.chat;
    },
    onSuccess: store,
  });

  const mutations = [send, answer, confirm, reject, stop, unpin];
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
    unpin: unpin.mutate,
    busy: mutations.some((item) => item.isPending),
  };
}
