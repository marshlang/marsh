pub mod checker;
pub mod generics;
pub mod ir;
pub mod loader;

pub use checker::{CheckError, Checker};
pub use loader::{load_file, LoadedProgram};
