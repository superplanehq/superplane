package aws

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/aws/cloudwatch"
	"github.com/superplanehq/superplane/pkg/integrations/aws/codeartifact"
	"github.com/superplanehq/superplane/pkg/integrations/aws/codepipeline"
	"github.com/superplanehq/superplane/pkg/integrations/aws/ec2"
	"github.com/superplanehq/superplane/pkg/integrations/aws/ecr"
	"github.com/superplanehq/superplane/pkg/integrations/aws/ecs"
	"github.com/superplanehq/superplane/pkg/integrations/aws/lambda"
	"github.com/superplanehq/superplane/pkg/integrations/aws/prometheus"
	"github.com/superplanehq/superplane/pkg/integrations/aws/route53"
	"github.com/superplanehq/superplane/pkg/integrations/aws/sns"
	"github.com/superplanehq/superplane/pkg/integrations/aws/sqs"
)

func (a *AWS) RunnerActions() []core.CallableIntegrationAction {
	alarm := callFields{strings: []string{"alarmName", "alarmArn", "stateValue", "region", "metricName", "namespace", "alarmDescription"}, numbers: []string{"threshold", "period", "evaluationPeriods"}, booleans: []string{"actionsEnabled"}}.schema()
	instance := callFields{strings: []string{"instanceId", "instanceType", "imageId", "state", "name", "region", "subnetId", "vpcId", "publicIpAddress", "privateIpAddress"}}.schema()
	image := callFields{strings: []string{"imageId", "state", "name", "description", "architecture"}}.schema()
	packageVersions := objectResult(map[string]any{"successfulVersions": objectResult(nil), "failedVersions": objectResult(nil)})
	service := objectResult(map[string]any{"service": callFields{strings: []string{"serviceArn", "serviceName", "clusterArn", "status", "taskDefinition"}, numbers: []string{"desiredCount", "runningCount", "pendingCount"}}.schema()})
	topic := callFields{strings: []string{"topicArn", "name", "owner", "displayName"}, booleans: []string{"fifoTopic", "contentBasedDeduplication"}}.schema()
	workspace := objectResult(map[string]any{"workspace": objectResult(map[string]any{"workspaceId": textResult(), "alias": textResult(), "arn": textResult(), "status": statusResult("statusCode")})})
	namespace := objectResult(map[string]any{"workspaceId": textResult(), "namespace": objectResult(map[string]any{"name": textResult(), "arn": textResult(), "data": textResult(), "status": statusResult("statusCode")})})
	metricQuery := objectResult(map[string]any{"resultType": textResult(), "result": arrayResult(map[string]any{})})
	change := objectResult(map[string]any{"change": callFields{strings: []string{"id", "status", "submittedAt"}}.schema(), "record": callFields{strings: []string{"name", "type"}}.schema()})
	scan := objectResult(map[string]any{"repositoryName": textResult(), "imageScanStatus": statusResult("status"), "imageId": callFields{strings: []string{"imageDigest", "imageTag"}}.schema(), "imageScanFindings": objectResult(nil)})

	calls := []core.CallableIntegrationAction{
		result(&cloudwatch.CreateAlarm{}, false, alarm),
		patchResult(&cloudwatch.UpdateAlarm{}, alarm),
		result(&cloudwatch.GetAlarm{}, true, alarm),
		result(&cloudwatch.DeleteAlarm{}, false, callFields{strings: []string{"alarmName", "alarmArn"}, booleans: []string{"deleted"}}.schema()),
		result(&cloudwatch.AddLogEvent{}, false, callFields{strings: []string{"logGroup", "logStream", "message", "timestamp"}}.schema()),
		result(&codeartifact.CopyPackageVersions{}, false, packageVersions),
		result(&codeartifact.CreateRepository{}, false, repositoryResult()),
		result(&codeartifact.DeletePackageVersions{}, false, packageVersions),
		result(&codeartifact.DeleteRepository{}, false, repositoryResult()),
		result(&codeartifact.DisposePackageVersions{}, false, packageVersions),
		result(&codeartifact.GetPackageVersion{}, true, objectResult(map[string]any{"packageVersion": callFields{strings: []string{"packageName", "version", "status", "format", "namespace", "revision"}}.schema(), "assets": arrayResult(callFields{strings: []string{"name"}, numbers: []string{"size"}}.schema())})),
		result(&codeartifact.UpdatePackageVersionsStatus{}, false, packageVersions),
		result(&codepipeline.GetPipeline{}, true, objectResult(map[string]any{"pipeline": callFields{strings: []string{"name", "roleArn"}, numbers: []string{"version"}}.schema(), "metadata": objectResult(nil)})),
		result(&codepipeline.GetPipelineExecution{}, true, callFields{strings: []string{"pipelineExecutionId", "pipelineName", "status", "statusSummary", "executionMode", "executionType"}, numbers: []string{"pipelineVersion"}}.schema()),
		result(&codepipeline.RetryStageExecution{}, false, objectResult(map[string]any{"pipeline": callFields{strings: []string{"name", "executionId", "stageName", "status"}}.schema()})),
		(&codepipeline.RunPipeline{}).RunnerAction(),
		acceptedResult(&ecs.CreateService{}, service, "Create an ECS service. Use describeService to check deployment status."),
		result(&ecs.DescribeService{}, true, service),
		(&ecs.RunTask{}).RunnerAction(),
		pendingResult(&ecs.StopTask{}, ecsTaskResult(), "Request an ECS task stop. Use describeTask to check status.", func(meta any) any {
			return map[string]any{"task": map[string]any{"taskArn": meta.(ecs.StopTaskExecutionMetadata).TaskARN, "desiredStatus": "STOPPED"}}
		}),
		(&ecs.UpdateService{}).RunnerAction(service),
		result(&ec2.AllocateElasticIP{}, false, callFields{strings: []string{"allocationId", "publicIp", "domain", "region"}}.schema()),
		result(&ec2.ManageElasticIP{}, false, callFields{strings: []string{"allocationId", "associationId", "instanceId", "region"}, booleans: []string{"disassociated"}}.schema()),
		pendingResult(&ec2.CopyImage{}, objectResult(map[string]any{"image": image}), "Start an AMI copy. Use getImage to check status.", func(meta any) any {
			m := meta.(ec2.CopyImageExecutionMetadata)
			return imageReference(m.ImageID, m.State)
		}),
		pendingResult(&ec2.CreateImage{}, objectResult(map[string]any{"image": image}), "Start AMI creation. Use getImage to check status.", func(meta any) any {
			m := meta.(ec2.CreateImageExecutionMetadata)
			return imageReference(m.ImageID, m.State)
		}),
		pendingResult(&ec2.CreateInstance{}, instance, "Launch an EC2 instance. Use getInstance or describeInstanceStatus to check status.", func(meta any) any {
			return map[string]any{"instanceId": meta.(ec2.CreateInstanceExecutionMetadata).InstanceID, "state": "pending"}
		}),
		(&ec2.CreateLoadBalancer{}).RunnerAction(),
		result(&ec2.DeregisterImage{}, false, callFields{strings: []string{"imageId", "requestId", "region"}, booleans: []string{"deregistered"}}.schema()),
		pendingResult(&ec2.DeleteInstance{}, instance, "Request instance termination. Use getInstance to check status.", func(meta any) any {
			return map[string]any{"instanceId": meta.(ec2.DeleteInstanceExecutionMetadata).InstanceID, "state": "shutting-down"}
		}),
		pendingResult(&ec2.DeleteLoadBalancer{}, loadBalancerResult(), "Request load balancer deletion. Use describeLoadBalancer to check status.", func(meta any) any {
			return map[string]any{"loadBalancerArn": meta.(ec2.DeleteLoadBalancerExecutionMetadata).LoadBalancerARN, "state": "deleting"}
		}),
		result(&ec2.DisableImage{}, false, callFields{strings: []string{"imageId", "requestId", "region"}, booleans: []string{"disabled"}}.schema()),
		result(&ec2.DisableImageDeprecation{}, false, callFields{strings: []string{"imageId", "requestId", "region"}, booleans: []string{"deprecationEnabled"}}.schema()),
		result(&ec2.EnableImage{}, false, callFields{strings: []string{"imageId", "requestId", "region"}, booleans: []string{"enabled"}}.schema()),
		result(&ec2.EnableImageDeprecation{}, false, callFields{strings: []string{"imageId", "requestId", "region", "deprecateAt"}, booleans: []string{"deprecationEnabled"}}.schema()),
		result(&ec2.GetImage{}, true, objectResult(map[string]any{"image": image})),
		result(&ec2.GetInstance{}, true, instance),
		result(&ec2.GetInstanceMetrics{}, true, callFields{strings: []string{"instanceId", "region", "start", "end", "lookbackPeriod"}, numbers: []string{"avgCpuUsagePercent", "avgNetworkInBytesPerSec", "avgNetworkOutBytesPerSec", "totalNetworkInBytes", "totalNetworkOutBytes"}}.schema()),
		(&ec2.ManageInstancePower{}).RunnerAction(),
		result(&ec2.ReleaseElasticIP{}, false, callFields{strings: []string{"allocationId", "region"}}.schema()),
		result(&sns.GetTopic{}, true, topic),
		result(&sns.GetSubscription{}, true, callFields{strings: []string{"subscriptionArn", "topicArn", "protocol", "endpoint", "owner"}, booleans: []string{"pendingConfirmation", "rawMessageDelivery"}}.schema()),
		result(&sns.CreateTopic{}, false, topic),
		result(&sns.DeleteTopic{}, false, callFields{strings: []string{"topicArn"}, booleans: []string{"deleted"}}.schema()),
		result(&sns.PublishMessage{}, false, callFields{strings: []string{"topicArn", "messageId"}}.schema()),
		result(&ecr.GetImage{}, true, callFields{strings: []string{"registryId", "repositoryName", "imageDigest", "imageManifestMediaType", "artifactMediaType", "imagePushedAt"}, numbers: []string{"imageSizeInBytes"}}.schema()),
		result(&ecr.GetImageScanFindings{}, true, scan),
		(&ecr.ScanImage{}).RunnerAction(),
		acceptedResult(&prometheus.CreateWorkspace{}, workspace, "Start workspace creation. Use getWorkspace to check status."),
		result(&prometheus.GetWorkspace{}, true, workspace),
		requestResult(&prometheus.UpdateWorkspace{}, callFields{strings: []string{"workspaceId", "alias"}, booleans: []string{"requestAccepted"}}.schema(), "Request a workspace update. Use getWorkspace to check status.", "updated"),
		requestResult(&prometheus.DeleteWorkspace{}, callFields{strings: []string{"workspaceId"}, booleans: []string{"requestAccepted"}}.schema(), "Request workspace deletion. Use getWorkspace to check status.", "deleted"),
		acceptedResult(&prometheus.CreateRuleGroupNamespace{}, namespace, "Start rule group namespace creation. Use getRuleGroupNamespace to check status."),
		result(&prometheus.GetRuleGroupNamespace{}, true, namespace),
		acceptedResult(&prometheus.UpdateRuleGroupNamespace{}, namespace, "Request a rule group namespace update. Use getRuleGroupNamespace to check status."),
		requestResult(&prometheus.DeleteRuleGroupNamespace{}, callFields{strings: []string{"workspaceId", "namespace"}, booleans: []string{"requestAccepted"}}.schema(), "Request rule group namespace deletion. Use getRuleGroupNamespace to check status.", "deleted"),
		result(&prometheus.Query{}, true, metricQuery),
		result(&prometheus.QueryRange{}, true, metricQuery),
		(&lambda.RunFunction{}).RunnerAction(),
		result(&sqs.SendMessage{}, false, callFields{strings: []string{"queueUrl", "messageId"}}.schema()),
		result(&sqs.GetQueue{}, true, objectResult(map[string]any{"queueUrl": textResult(), "attributes": map[string]any{"type": "object", "additionalProperties": textResult()}})),
		result(&sqs.CreateQueue{}, false, callFields{strings: []string{"queueUrl", "queueName"}}.schema()),
		result(&sqs.DeleteQueue{}, false, callFields{strings: []string{"queueUrl"}, booleans: []string{"deleted"}}.schema()),
		requestResult(&sqs.PurgeQueue{}, callFields{strings: []string{"queueUrl"}, booleans: []string{"requestAccepted"}}.schema(), "Request an SQS queue purge. AWS can take up to 60 seconds to remove messages.", "purged"),
		pendingResult(&route53.CreateRecord{}, change, "Submit a DNS record creation. Use getChange to check propagation.", recordChangeReference),
		pendingResult(&route53.UpsertRecord{}, change, "Submit a DNS record upsert. Use getChange to check propagation.", recordChangeReference),
		pendingResult(&route53.DeleteRecord{}, change, "Submit a DNS record deletion. Use getChange to check propagation.", recordChangeReference),
		(&ec2.UpdateInstance{}).RunnerAction(),
		(&ecs.ExecuteCommand{}).RunnerAction(),
	}
	calls = append(calls, cloudwatch.QueryOperations()...)
	return append(calls, companionActions()...)
}

func result(action core.Action, readOnly bool, schema map[string]any) canvasCall {
	return canvasCall{Action: action, definition: core.ActionCallDefinition{ReadOnly: readOnly, OutputSchema: schema}}
}

func patchResult(action core.Action, schema map[string]any) canvasCall {
	call := result(action, false, schema)
	call.definition.PartialUpdate = true
	return call
}

func acceptedResult(action core.Action, schema map[string]any, description string) canvasCall {
	call := result(action, false, schema)
	call.definition.Description = description
	return call
}

func requestResult(action core.Action, schema map[string]any, description, canvasFlag string) canvasCall {
	call := acceptedResult(action, schema, description)
	call.project = func(result any) any {
		payload := result.(map[string]any)
		payload["requestAccepted"] = payload[canvasFlag]
		delete(payload, canvasFlag)
		return payload
	}
	return call
}

func pendingResult(action core.Action, schema map[string]any, description string, pending func(any) any) canvasCall {
	call := acceptedResult(action, schema, description)
	call.pending = pending
	return call
}

func objectResult(fields map[string]any) map[string]any {
	if fields == nil {
		fields = map[string]any{}
	}
	return map[string]any{"type": "object", "properties": fields}
}

func textResult() map[string]any { return map[string]any{"type": "string"} }

func arrayResult(items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items}
}

func statusResult(name string) map[string]any {
	return objectResult(map[string]any{name: textResult()})
}

func imageReference(id, state string) any {
	if state == "" {
		state = "pending"
	}
	return map[string]any{"image": map[string]any{"imageId": id, "state": state}}
}

func recordChangeReference(meta any) any {
	m := meta.(route53.RecordChangePollMetadata)
	return map[string]any{"change": route53.ChangeInfo{ID: m.ChangeID, Status: "PENDING", SubmittedAt: m.SubmittedAt},
		"record": map[string]any{"name": m.RecordName, "type": m.RecordType}}
}

func loadBalancerResult() map[string]any {
	return callFields{strings: []string{"loadBalancerArn", "name", "dnsName", "scheme", "type", "state", "vpcId", "region"}}.schema()
}

func repositoryResult() map[string]any {
	return objectResult(map[string]any{"repository": callFields{strings: []string{"name", "arn", "domainName", "domainOwner", "description"}}.schema()})
}

func ecsTaskResult() map[string]any {
	task := callFields{strings: []string{"taskArn", "clusterArn", "desiredStatus", "lastStatus", "stoppedReason"}}.schema()
	task["properties"].(map[string]any)["containers"] = arrayResult(callFields{strings: []string{"name", "lastStatus", "reason"}, numbers: []string{"exitCode"}}.schema())
	return objectResult(map[string]any{"task": task})
}
