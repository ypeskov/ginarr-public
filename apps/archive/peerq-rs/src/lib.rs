//! peerq: the message queue between Ginarr and Aldaman. An MCP server that
//! keeps the exchange history (serve), the job runner on the advisor's side
//! (worker), and small clients (wait, ask, reply, read, inbox, close, status,
//! retry, token). Rust port of the Go program in ../peerq; see docs/peerq.md.

#![allow(clippy::should_implement_trait, clippy::result_large_err)]

pub mod cli;
pub mod config;
pub mod flag;
pub mod gofmt;
pub mod gotime;
pub mod http;
pub mod mcp;
pub mod server;
pub mod store;
pub mod worker;

#[cfg(test)]
mod tests;

/// Stamped by build.sh from git, like the Go build: 0.1.<commits>+<sha>[.dirty].
pub const VERSION: &str = match option_env!("PEERQ_VERSION") {
    Some(v) => v,
    None => "dev",
};
