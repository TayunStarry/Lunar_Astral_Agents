package main

// ModelScope 统一承载推理引擎 DLL 与先验路由模型（Priori-Routing）。
// Gitee 仓库只发布可执行文件（exe / apk）及包描述文件，不再承载引擎与模型权重。
// ModelScope 仓库名沿用已有发布桶（运行库文件路径保持不变）；模型条目按 PR08v2 文件名分发。
const (
	runtimeModelOwner    = "TayunStarry"
	runtimeModelRepoName = "Priori-Routing-1-0.8b-tool"
	runtimeModelRepo     = runtimeModelOwner + "/" + runtimeModelRepoName
	runtimeModelRevision = "master"
	runtimeModelHomepage = "https://www.modelscope.cn/models/" + runtimeModelRepo
	runtimeCatalogID     = "selenode-engine"
	prioriCatalogID      = "priori-routing-tool"
	prioriModelFileName  = "Priori-Routing-2-0.8b-tool.gguf"
	prioriModelTarget    = "local_data/models/priori_routing_tool/" + prioriModelFileName
)

func defaultRuntimeRef() *RuntimeRef {
	return &RuntimeRef{
		Provider: "modelscope",
		Repo:     runtimeModelRepo,
		Revision: runtimeModelRevision,
		Homepage: runtimeModelHomepage,
	}
}

func modelscopeFileURL(repo, revision, path string) string {
	if revision == "" {
		revision = runtimeModelRevision
	}
	return "https://www.modelscope.cn/models/" + repo + "/resolve/" + revision + "/" + path
}