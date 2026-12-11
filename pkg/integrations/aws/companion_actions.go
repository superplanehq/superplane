package aws

import (
	"fmt"
	"regexp"
	"strings"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/aws/cloudwatch"
	"github.com/superplanehq/superplane/pkg/integrations/aws/codeartifact"
	"github.com/superplanehq/superplane/pkg/integrations/aws/codepipeline"
	"github.com/superplanehq/superplane/pkg/integrations/aws/common"
	"github.com/superplanehq/superplane/pkg/integrations/aws/ec2"
	"github.com/superplanehq/superplane/pkg/integrations/aws/ecr"
	"github.com/superplanehq/superplane/pkg/integrations/aws/ecs"
	"github.com/superplanehq/superplane/pkg/integrations/aws/lambda"
	"github.com/superplanehq/superplane/pkg/integrations/aws/prometheus"
	"github.com/superplanehq/superplane/pkg/integrations/aws/route53"
	"github.com/superplanehq/superplane/pkg/integrations/aws/sns"
	"github.com/superplanehq/superplane/pkg/integrations/aws/sqs"
)

type companionInput struct {
	http        core.HTTPContext
	credentials *awssdk.Credentials
	values      map[string]any
}

func (c companionInput) text(name string) string {
	value, _ := c.values[name].(string)
	return strings.TrimSpace(value)
}

func (c companionInput) region() string { return c.text("region") }

func companionActions() []core.CallableIntegrationAction {
	fields := func(names ...string) []configuration.Field {
		result := []configuration.Field{common.CallRegionField()}
		for _, name := range names {
			key, optional := strings.CutSuffix(name, "?")
			result = append(result, common.CallStringField(key, "", !optional))
		}
		return result
	}
	stringFields := func(names ...string) map[string]any { return callFields{strings: names}.schema() }
	return []core.CallableIntegrationAction{
		listCompanion("cloudwatch.listAlarms", "List CloudWatch alarms", "alarms", fields(), stringFields("alarmName", "alarmArn", "stateValue"), func(c companionInput) ([]cloudwatch.MetricAlarm, error) {
			return cloudwatch.NewClient(c.http, c.credentials, c.region()).ListAlarms()
		}),
		listCompanion("cloudwatch.listLogGroups", "List CloudWatch Logs groups", "logGroups", fields("prefix?"), stringFields("name", "arn"), func(c companionInput) ([]cloudwatch.LogGroup, error) {
			return cloudwatch.NewLogsClient(c.http, c.credentials, c.region()).DescribeLogGroups(c.text("prefix"))
		}),
		listCompanion("codeArtifact.listDomains", "List CodeArtifact domains", "domains", fields(), stringFields("name", "owner", "arn"), func(c companionInput) ([]codeartifact.Domain, error) {
			return codeartifact.NewClient(c.http, c.credentials, c.region()).ListDomains()
		}),
		listCompanion("codeArtifact.listRepositories", "List repositories in a CodeArtifact domain", "repositories", fields("domain"), stringFields("name", "arn", "domainName"), func(c companionInput) ([]codeartifact.Repository, error) {
			return codeartifact.NewClient(c.http, c.credentials, c.region()).ListRepositories(c.text("domain"))
		}),
		listCompanion("codepipeline.listPipelines", "List CodePipeline pipelines", "pipelines", fields(), stringFields("name"), func(c companionInput) ([]codepipeline.PipelineSummary, error) {
			return codepipeline.NewClient(c.http, c.credentials, c.region()).ListPipelines()
		}),
		listCompanion("codepipeline.listPipelineExecutions", "List executions of a pipeline", "executions", fields("pipeline"), stringFields("pipelineExecutionId", "status"), func(c companionInput) ([]codepipeline.PipelineExecutionSummary, error) {
			return codepipeline.NewClient(c.http, c.credentials, c.region()).ListPipelineExecutionSummaries(c.text("pipeline"))
		}),
		companion("codepipeline.stopPipelineExecution", "Request a pipeline execution stop", fields("pipeline", "execution", "reason?"), false, stopRequestedSchema(), func(c companionInput) (any, error) {
			err := codepipeline.NewClient(c.http, c.credentials, c.region()).StopPipelineExecution(c.text("pipeline"), c.text("execution"), c.text("reason"), false)
			return map[string]any{"stopRequested": true}, err
		}),
		listCompanion("ecs.listClusters", "List ECS clusters", "clusters", fields(), stringFields("clusterArn", "clusterName", "status"), func(c companionInput) ([]ecs.Cluster, error) {
			return ecs.NewClient(c.http, c.credentials, c.region()).ListClusters()
		}),
		listCompanion("ecs.listServices", "List ECS service ARNs in a cluster", "services", fields("cluster"), textResult(), func(c companionInput) ([]string, error) {
			return ecs.NewClient(c.http, c.credentials, c.region()).ListServices(c.text("cluster"))
		}),
		listCompanion("ecs.listTasks", "List ECS task ARNs in a cluster", "tasks", fields("cluster"), textResult(), func(c companionInput) ([]string, error) {
			return ecs.NewClient(c.http, c.credentials, c.region()).ListTasks(c.text("cluster"))
		}),
		companion("ecs.describeTask", "Get an ECS task status and container results", fields("cluster", "task"), true, ecsTaskResult(), func(c companionInput) (any, error) {
			response, err := ecs.NewClient(c.http, c.credentials, c.region()).DescribeTasks(c.text("cluster"), []string{c.text("task")})
			if err != nil {
				return nil, err
			}
			if len(response.Tasks) != 1 {
				return nil, fmt.Errorf("AWS did not return the requested task")
			}
			return map[string]any{"task": response.Tasks[0]}, nil
		}),
		companion("ecs.getCommandSession", "Get ECS Exec session status", fields("sessionId"), true, stringFields("sessionId", "status"), func(c companionInput) (any, error) {
			id, err := ecsSessionReference(c)
			if err != nil {
				return nil, err
			}
			status, err := ec2.NewClient(c.http, c.credentials, c.region()).GetECSSessionStatus(id)
			return map[string]any{"sessionId": id, "status": status}, err
		}),
		companion("ecs.terminateCommandSession", "Terminate an ECS Exec session", fields("sessionId"), false, stopRequestedSchema(), func(c companionInput) (any, error) {
			id, err := ecsSessionReference(c)
			if err != nil {
				return nil, err
			}
			err = ec2.NewClient(c.http, c.credentials, c.region()).TerminateECSSession(id)
			return map[string]any{"stopRequested": true}, err
		}),
		listCompanion("ec2.listInstances", "List EC2 instances", "instances", fields(), stringFields("instanceId", "name", "state"), func(c companionInput) ([]ec2.Instance, error) {
			return ec2.NewClient(c.http, c.credentials, c.region()).ListInstances()
		}),
		listCompanion("ec2.listLoadBalancers", "List load balancers", "loadBalancers", fields(), loadBalancerResult(), func(c companionInput) ([]ec2.LoadBalancer, error) {
			return ec2.NewClient(c.http, c.credentials, c.region()).ListLoadBalancers()
		}),
		companion("ec2.describeLoadBalancer", "Get load balancer state", fields("loadBalancerArn"), true, loadBalancerResult(), func(c companionInput) (any, error) {
			lb, err := ec2.NewClient(c.http, c.credentials, c.region()).DescribeLoadBalancer(c.text("loadBalancerArn"))
			if ec2.IsLoadBalancerNotFound(err) {
				return map[string]any{"loadBalancerArn": c.text("loadBalancerArn"), "state": "notFound"}, nil
			}
			return lb, err
		}),
		companion("ec2.describeInstanceStatus", "Get instance state and system checks", fields("instance"), true, stringFields("instanceId", "state", "instanceStatus", "systemStatus"), func(c companionInput) (any, error) {
			status, err := ec2.NewClient(c.http, c.credentials, c.region()).DescribeInstanceStatus(c.text("instance"))
			if err != nil {
				return nil, err
			}
			return map[string]any{"instanceId": status.InstanceID, "state": status.InstanceState, "instanceStatus": status.InstanceStatus, "systemStatus": status.SystemStatus}, nil
		}),
		listCompanion("sns.listTopics", "List SNS topics", "topics", fields(), stringFields("topicArn", "name"), func(c companionInput) ([]sns.Topic, error) {
			return sns.NewClient(c.http, c.credentials, c.region()).ListTopics()
		}),
		listCompanion("sns.listSubscriptions", "List subscriptions for an SNS topic", "subscriptions", fields("topicArn"), stringFields("subscriptionArn", "topicArn", "protocol", "endpoint"), func(c companionInput) ([]sns.Subscription, error) {
			return sns.NewClient(c.http, c.credentials, c.region()).ListSubscriptionsByTopic(c.text("topicArn"))
		}),
		listCompanion("ecr.listRepositories", "List ECR repositories", "repositories", fields(), stringFields("repositoryName", "repositoryUri", "repositoryArn"), func(c companionInput) ([]ecr.Repository, error) {
			return ecr.NewClient(c.http, c.credentials, c.region()).ListRepositories()
		}),
		listCompanion("prometheus.listWorkspaces", "List Prometheus workspaces", "workspaces", fields("alias?"), objectResult(map[string]any{"workspaceId": textResult(), "alias": textResult(), "status": statusResult("statusCode")}), func(c companionInput) ([]prometheus.WorkspaceSummary, error) {
			return prometheus.NewClient(c.http, c.credentials, c.region()).ListWorkspaces(c.text("alias"))
		}),
		listCompanion("prometheus.listRuleGroupNamespaces", "List rule group namespaces in a workspace", "namespaces", fields("workspace"), objectResult(map[string]any{"name": textResult(), "arn": textResult(), "status": statusResult("statusCode")}), func(c companionInput) ([]prometheus.RuleGroupsNamespaceSummary, error) {
			return prometheus.NewClient(c.http, c.credentials, c.region()).ListRuleGroupsNamespaces(c.text("workspace"))
		}),
		listCompanion("lambda.listFunctions", "List Lambda functions", "functions", fields(), stringFields("FunctionName", "FunctionArn"), func(c companionInput) ([]lambda.FunctionSummary, error) {
			return lambda.NewClient(c.http, c.credentials, c.region()).ListFunctions()
		}),
		companion("sqs.listQueues", "List one page of SQS queues", fields("prefix?", "cursor?"), true,
			objectResult(map[string]any{"queues": arrayResult(stringFields("URL", "Name")), "nextCursor": textResult()}), func(c companionInput) (any, error) {
				queues, nextCursor, err := sqs.NewClient(c.http, c.credentials, c.region()).ListQueuePage(c.text("prefix"), c.text("cursor"))
				return map[string]any{"queues": queues, "nextCursor": nextCursor}, err
			}),
		listCompanion("route53.listHostedZones", "List Route 53 hosted zones", "hostedZones", nil, stringFields("id", "name"), func(c companionInput) ([]route53.HostedZoneSummary, error) {
			return route53.NewClient(c.http, c.credentials).ListHostedZones()
		}),
		companion("route53.getChange", "Get DNS change propagation status", []configuration.Field{common.CallStringField("changeId", "Route 53 change ID", true)}, true, stringFields("id", "status", "submittedAt"), func(c companionInput) (any, error) {
			id := strings.TrimPrefix(c.text("changeId"), "/change/")
			if !route53ChangeID.MatchString(id) {
				return nil, &core.ActionInputError{Err: fmt.Errorf("use a Route 53 change ID")}
			}
			return route53.NewClient(c.http, c.credentials).GetChange("/change/" + id)
		}),
	}
}

var route53ChangeID = regexp.MustCompile(`^[A-Z0-9]+$`)
var ecsSessionID = regexp.MustCompile(`^ecs-execute-command-[a-zA-Z0-9-]+$`)

func ecsSessionReference(input companionInput) (string, error) {
	id := input.text("sessionId")
	if !ecsSessionID.MatchString(id) {
		return "", &core.ActionInputError{Err: fmt.Errorf("use an ECS Exec session ID")}
	}
	return id, nil
}

func stopRequestedSchema() map[string]any {
	return callFields{booleans: []string{"stopRequested"}}.schema()
}

func listCompanion[T any](name, description, field string, fields []configuration.Field, schema map[string]any, list func(companionInput) ([]T, error)) core.CallableIntegrationAction {
	return companion(name, description, fields, true, objectResult(map[string]any{field: arrayResult(schema)}), func(ctx companionInput) (any, error) {
		items, err := list(ctx)
		if err != nil {
			return nil, err
		}
		if items == nil {
			items = []T{}
		}
		return map[string]any{field: items}, nil
	})
}

func companion(name, description string, fields []configuration.Field, readOnly bool, schema map[string]any, invoke func(companionInput) (any, error)) core.CallableIntegrationAction {
	return common.RunnerAction{ID: "aws." + name, Summary: description, Fields: fields,
		Definition: core.ActionCallDefinition{ReadOnly: readOnly, OutputSchema: schema},
		Invoke: func(ctx core.ActionCallContext) (any, error) {
			credentials, err := common.CredentialsFromInstallation(ctx.Integration)
			if err != nil {
				return nil, err
			}
			return invoke(companionInput{ctx.HTTP, credentials, ctx.Configuration.(map[string]any)})
		},
	}
}
