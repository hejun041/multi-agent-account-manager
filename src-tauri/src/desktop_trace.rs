//! Local manager events only. Never send trace details to the model or chat sync.
use serde::Serialize;
use serde_json::Value;
use tauri::{AppHandle, Emitter};

pub struct Trace<'a> {
  pub app: &'a AppHandle,
  pub message: &'a str,
}

#[derive(Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Action {
  pub step: u32,
  pub index: usize,
  pub phase: &'static str,
  pub purpose: String,
  pub source: &'static str,
  pub label: String,
  pub command: Option<String>,
}

impl Trace<'_> {
  pub fn emit(&self, action: &Action) {
    let _ = self.app.emit_to("manager", "direct-tool-trace", (self.message, action));
  }
}

pub const GUIDE: &str = "\n使用桌面工具时，在 display_purpose 中用一句简短中文向用户说明本次操作的目的。其它工具可随 tool_calls 在公开 content 首行写「目的：」和说明。不要输出私密推理、凭据、命令原文或工具结果。不要单独发一轮说明。最终答复无需此前缀。";

// Decorate only the built-in desktop schemas, never external MCP contracts.
pub fn add_purpose_field(tools: &mut [Value]) {
  for tool in tools {
    let Some(params) = tool.pointer_mut("/function/parameters") else { continue };
    if !params["properties"].is_object() { continue; }
    params["properties"]["display_purpose"] = serde_json::json!({
      "type":"string", "description":"一句简短中文，公开说明这次操作要解决什么问题，不含凭据、隐私或内部推理。"
    });
    if params["required"].is_null() { params["required"] = serde_json::json!([]); }
    if let Some(required) = params["required"].as_array_mut() {
      required.push(Value::from("display_purpose"));
    }
  }
}

pub fn take_purpose(args: &mut Value) -> Option<String> {
  let value = args.as_object_mut()?.remove("display_purpose")?;
  let text = value.as_str()?.trim();
  (!text.is_empty() && safe_text(text)).then(|| clip(text, 200))
}

fn clip(s: &str, limit: usize) -> String {
  let mut chars = s.chars();
  let mut out: String = chars.by_ref().take(limit).collect();
  if chars.next().is_some() { out.push('…'); }
  out
}

fn safe_text(s: &str) -> bool {
  let lower = s.to_ascii_lowercase();
  !["<think", "</think", "bearer ", "authorization", "cookie", "password", "api_key",
    "api-key", "apikey", "token", "secret", "private key", "sk-", "ghp_", "密码", "口令"]
    .iter().any(|part| lower.contains(part))
}

fn purpose(msg: &Value) -> (String, &'static str) {
  // Only the explicit public summary fields and the marked introduction qualify.
  let summary = msg.get("reasoning_summary").or_else(|| msg.pointer("/reasoning/summary"));
  let summary = summary.and_then(|v| v.as_str().or_else(|| v.pointer("/0/text")?.as_str()));
  let intro = msg["content"].as_str().and_then(|s| s.trim().lines().next())
    .and_then(|s| s.strip_prefix("目的：").or_else(|| s.strip_prefix("目的:")));
  for (value, source) in [(summary, "summary"), (intro, "model")] {
    if let Some(line) = value.map(str::trim).filter(|v| !v.is_empty() && safe_text(v)) {
      return (clip(line, 200), source);
    }
  }
  (String::new(), "action")
}

impl Action {
  pub fn new(step: u32, index: usize, msg: &Value, tool: &str, args: &Value, summary: &str) -> Self {
    let (purpose, source) = purpose(msg);
    let label = match tool {
      "desktop_shell" => "执行终端命令",
      "desktop_keyboard" => "键盘操作",
      "desktop_clipboard" => "剪贴板操作",
      _ if safe_text(summary) => summary,
      _ => "调用工具（已隐藏敏感参数）",
    };
    let command = if tool == "desktop_shell" {
      args["command"].as_str().map(|s| if safe_text(s) { clip(s, 16384) }
        else { "命令可能含敏感信息，已隐藏".into() })
    } else { None };
    Self { step, index, phase: "waiting", purpose, source, label: clip(label, 300), command }
  }

  pub fn finish(&mut self, trace: Option<&Trace<'_>>, output: Option<&str>) {
    let code = output.filter(|_| self.command.is_some())
      .and_then(|s| s.lines().next()?.strip_prefix("exit_code=")?.parse::<i32>().ok());
    if let Some(n) = code { self.label.push_str(&format!(" · 退出码 {n}")); }
    self.report(trace, match (output, code) {
      (None, _) => "failed",
      (_, Some(n)) if n != 0 => "failed",
      _ => "done",
    });
  }

  pub fn report(&mut self, trace: Option<&Trace<'_>>, phase: &'static str) {
    self.phase = phase;
    if let Some(t) = trace { t.emit(self); }
  }
}

#[cfg(test)]
mod tests {
  use super::*;
  use serde_json::json;

  #[test]
  fn purpose_is_display_only() {
    let mut tools = [json!({"function":{"parameters":{"properties":{},"required":["command"]}}})];
    add_purpose_field(&mut tools);
    assert_eq!(tools[0]["function"]["parameters"]["required"], json!(["command","display_purpose"]));
    let mut args = json!({"command":"ls","display_purpose":"查看目录"});
    assert_eq!(take_purpose(&mut args).as_deref(), Some("查看目录"));
    assert_eq!(args,json!({"command":"ls"}));
    let mut action = Action::new(1,0,&json!({}),"desktop_shell",&args,"");
    action.finish(None,Some("exit_code=1\nSTDERR:\nprivate"));
    assert_eq!(action.phase,"failed");
    assert!(!serde_json::to_string(&action).unwrap().contains("private"));
  }
  #[test]
  fn only_explicit_public_fields() {
    let mut msg = json!({"reasoning_content":"hidden","reasoning":"hidden","content":"unmarked"});
    assert_eq!(purpose(&msg), (String::new(), "action"));
    msg["content"] = json!("目的：检查目录\n其它信息");
    assert_eq!(purpose(&msg), ("检查目录".into(), "model"));
    msg["reasoning"] = json!({"summary":[{"text":"确认路径"}]});
    assert_eq!(purpose(&msg), ("确认路径".into(), "summary"));
  }
  #[test]
  fn private_inputs_are_not_copied_to_history() {
    let msg = json!({"content":"目的：password=hidden"});
    for tool in ["desktop_keyboard","desktop_clipboard","desktop_shell"] {
      let a = Action::new(1,0,&msg,tool,&json!({"command":"TOKEN=hidden"}),"hidden");
      assert!(!serde_json::to_string(&a).unwrap().contains("hidden"));
    }
  }
}
