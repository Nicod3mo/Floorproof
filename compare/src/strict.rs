//! Object-only deserialization.
//!
//! Serde's derived `Deserialize` for a struct also accepts a JSON array of the field
//! values in declaration order, so `"position": [6.4, 0, 5.4]` would quietly become
//! x = 6.4, y = 0, z = 5.4. The manifest format is objects only, and the API stores and
//! serves the imported JSON as it was sent (the UI reads it by field name), so anything
//! the comparator accepts must have the documented object shape. These helpers go
//! through `Deserializer::deserialize_map`, which accepts nothing but objects.

use std::fmt;
use std::marker::PhantomData;

use serde::de::value::MapAccessDeserializer;
use serde::de::{Deserialize, Deserializer, MapAccess, Visitor};

/// A struct that is written as a JSON object.
pub(crate) trait JsonObject {
    /// Ends the "invalid type: ..., expected ..." message when something else is found.
    const EXPECTING: &'static str;
}

/// Deserializes the wrapped struct from a JSON object, and from nothing else.
#[derive(Debug)]
pub(crate) struct Object<T>(pub(crate) T);

impl<'de, T> Deserialize<'de> for Object<T>
where
    T: Deserialize<'de> + JsonObject,
{
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        struct ObjectVisitor<T>(PhantomData<T>);

        impl<'de, T> Visitor<'de> for ObjectVisitor<T>
        where
            T: Deserialize<'de> + JsonObject,
        {
            type Value = T;

            fn expecting(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
                formatter.write_str(T::EXPECTING)
            }

            fn visit_map<A: MapAccess<'de>>(self, map: A) -> Result<T, A::Error> {
                // The entries go to the struct's derived implementation, which still
                // rejects unknown, duplicate and missing fields.
                T::deserialize(MapAccessDeserializer::new(map))
            }
        }

        deserializer
            .deserialize_map(ObjectVisitor(PhantomData))
            .map(Object)
    }
}

/// `deserialize_with` helper for a struct-typed field.
pub(crate) fn object<'de, D, T>(deserializer: D) -> Result<T, D::Error>
where
    D: Deserializer<'de>,
    T: Deserialize<'de> + JsonObject,
{
    let Object(value) = Object::deserialize(deserializer)?;
    Ok(value)
}

/// `deserialize_with` helper for an optional struct-typed field; `null` means absent.
pub(crate) fn optional_object<'de, D, T>(deserializer: D) -> Result<Option<T>, D::Error>
where
    D: Deserializer<'de>,
    T: Deserialize<'de> + JsonObject,
{
    let value = Option::<Object<T>>::deserialize(deserializer)?;
    Ok(value.map(|Object(value)| value))
}

/// `deserialize_with` helper for an array of structs.
pub(crate) fn objects<'de, D, T>(deserializer: D) -> Result<Vec<T>, D::Error>
where
    D: Deserializer<'de>,
    T: Deserialize<'de> + JsonObject,
{
    let values = Vec::<Object<T>>::deserialize(deserializer)?;
    Ok(values.into_iter().map(|Object(value)| value).collect())
}
