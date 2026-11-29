-- name: LockDiningTable :one
SELECT id::text FROM "tables" WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: HasOpenOrderAtTable :one
SELECT EXISTS(SELECT 1 FROM order_tables ot JOIN orders o ON o.id=ot."orderId" WHERE ot."tableId"=sqlc.arg(arg_id)::text::uuid AND o.status IN ('DRAFT','SENT'));

-- name: HasActiveDiningTables :one
SELECT EXISTS(SELECT 1 FROM "tables" WHERE "diningAreaId"=sqlc.arg(arg_id)::text::uuid AND active);

-- name: LockCategoryProductionArea :one
SELECT "productionAreaId" FROM categories WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: QueryTableMap :one
SELECT (jsonb_build_object('areas',coalesce(jsonb_agg(jsonb_build_object(
 'id',da.id,'name',da.name,'sortOrder',da."sortOrder",'active',da.active,'tables',
 coalesce((SELECT jsonb_agg(to_jsonb(t)-'diningAreaId'-'createdAt'-'updatedAt'||jsonb_build_object('openOrder',(SELECT jsonb_build_object('id',o.id,'number',o.number,'status',o.status,'total',trim_scale(o.total)::text,'openedAt',o."openedAt",
 'joinedTables',coalesce((SELECT jsonb_agg(jsonb_build_object('id',jt.id,'number',jt.number,'name',jt.name,'diningArea',jsonb_build_object('id',da.id,'name',da.name)) ORDER BY ot2."joinedAt")
 FROM order_tables ot2 JOIN "tables" jt ON jt.id=ot2."tableId" JOIN dining_areas da ON da.id=jt."diningAreaId" WHERE ot2."orderId"=o.id AND jt.id<>t.id),'[]'::jsonb))
 FROM order_tables ot JOIN orders o ON o.id=ot."orderId" WHERE ot."tableId"=t.id AND o.status IN ('DRAFT','SENT') ORDER BY ot."joinedAt" DESC LIMIT 1)) ORDER BY t."sortOrder",t.number)
 FROM "tables" t WHERE t."diningAreaId"=da.id AND (sqlc.arg(arg_active_only) OR t.active)),'[]'::jsonb)) ORDER BY da."sortOrder",da.name),'[]'::jsonb)))::jsonb AS payload FROM dining_areas da WHERE (NULLIF(sqlc.arg(arg_area_id),'') IS NULL OR da.id=NULLIF(sqlc.arg(arg_area_id),'')::uuid) AND (sqlc.arg(arg_active_only) OR da.active);

-- name: ReadBusinessProfile :one
SELECT (to_jsonb(b)-'logoFileId'||jsonb_build_object('logo',(SELECT jsonb_build_object('id',f.id)||jsonb_build_object('originalName',f."originalName",'mimeType',f."mimeType",'size',f.size,'_assetBucket',f.bucket,'_assetKey',f."objectKey")
 FROM files f WHERE f.id=b."logoFileId")))::jsonb AS payload FROM businesses b WHERE b.id=sqlc.arg(arg_business_id)::text::uuid;

-- name: ReadProduct :one
SELECT (to_jsonb(p)-'categoryId'-'productionAreaId'||jsonb_build_object(
 'basePrice',trim_scale(p."basePrice")::text,
 'category',(SELECT jsonb_build_object('id',c.id,'name',c.name,'active',c.active) FROM categories c WHERE c.id=p."categoryId"),
 'productionArea',(SELECT jsonb_build_object('id',pa.id,'name',pa.name,'code',pa.code,'active',pa.active) FROM production_areas pa WHERE pa.id=p."productionAreaId"),
 'images',coalesce((SELECT jsonb_agg(to_jsonb(i)-'productId'||jsonb_build_object('originalName',f."originalName",'mimeType',f."mimeType",'size',f.size,'_assetBucket',f.bucket,'_assetKey',f."objectKey") ORDER BY i."isPrimary" DESC,i."sortOrder",i.id)
 FROM product_images i JOIN files f ON f.id=i."fileId" WHERE i."productId"=p.id),'[]'::jsonb),
 'variants',coalesce((SELECT jsonb_agg(to_jsonb(v)||jsonb_build_object('price',trim_scale(v.price)::text) ORDER BY v."sortOrder",v.name) FROM product_variants v WHERE v."productId"=p.id AND (NOT menu_only OR v.active AND v.available)),'[]'::jsonb),
 'modifierGroups',coalesce((SELECT jsonb_agg(to_jsonb(g)-'createdAt'-'updatedAt'||jsonb_build_object('sortOrder',l."sortOrder",'options',
 coalesce((SELECT jsonb_agg(to_jsonb(mo)||jsonb_build_object('priceDelta',trim_scale(mo."priceDelta")::text)-'modifierGroupId'-'createdAt'-'updatedAt' ORDER BY mo."sortOrder",mo.name) FROM modifier_options mo
 WHERE mo."modifierGroupId"=g.id AND (NOT menu_only OR mo.active AND mo.available)),'[]'::jsonb)) ORDER BY l."sortOrder",g.id)
 FROM product_modifier_groups l JOIN modifier_groups g ON g.id=l."modifierGroupId" WHERE l."productId"=p.id AND (NOT menu_only OR g.active)),'[]'::jsonb),
 'comboGroups',coalesce((SELECT jsonb_agg(to_jsonb(g)||jsonb_build_object('items',
 coalesce((SELECT jsonb_agg(to_jsonb(ci)-'comboGroupId'||jsonb_build_object('additionalPrice',trim_scale(ci."additionalPrice")::text) ORDER BY ci."sortOrder",ci.id) FROM combo_group_items ci
 WHERE ci."comboGroupId"=g.id AND (NOT menu_only OR ci.active)),'[]'::jsonb)) ORDER BY g."sortOrder",g.id) FROM combo_groups g WHERE g."comboProductId"=p.id),'[]'::jsonb)))::jsonb AS payload FROM products p CROSS JOIN (SELECT false AS menu_only) m WHERE p.id=sqlc.arg(arg_id)::text::uuid;

-- name: LockProductAvailability :one
SELECT "categoryId"::text,"productionAreaId",active FROM products WHERE id=sqlc.arg(arg_product_id)::text::uuid FOR UPDATE;

-- name: ReadProductMenu :one
SELECT (jsonb_build_object('categories',coalesce(jsonb_agg(to_jsonb(cat)-'active'-'productionAreaId'-'createdAt'-'updatedAt'||jsonb_build_object('products',items) ORDER BY cat."sortOrder",cat.name),'[]'::jsonb)))::jsonb AS payload FROM categories cat CROSS JOIN LATERAL (SELECT jsonb_agg(to_jsonb(p)-'categoryId'-'productionAreaId'||jsonb_build_object(
 'basePrice',trim_scale(p."basePrice")::text,
 'category',(SELECT jsonb_build_object('id',c.id,'name',c.name,'active',c.active) FROM categories c WHERE c.id=p."categoryId"),
 'productionArea',(SELECT jsonb_build_object('id',pa.id,'name',pa.name,'code',pa.code,'active',pa.active) FROM production_areas pa WHERE pa.id=p."productionAreaId"),
 'images',coalesce((SELECT jsonb_agg(to_jsonb(i)-'productId'||jsonb_build_object('originalName',f."originalName",'mimeType',f."mimeType",'size',f.size,'_assetBucket',f.bucket,'_assetKey',f."objectKey") ORDER BY i."isPrimary" DESC,i."sortOrder",i.id)
 FROM product_images i JOIN files f ON f.id=i."fileId" WHERE i."productId"=p.id),'[]'::jsonb),
 'variants',coalesce((SELECT jsonb_agg(to_jsonb(v)||jsonb_build_object('price',trim_scale(v.price)::text) ORDER BY v."sortOrder",v.name) FROM product_variants v WHERE v."productId"=p.id AND (NOT menu_only OR v.active AND v.available)),'[]'::jsonb),
 'modifierGroups',coalesce((SELECT jsonb_agg(to_jsonb(g)-'createdAt'-'updatedAt'||jsonb_build_object('sortOrder',l."sortOrder",'options',
 coalesce((SELECT jsonb_agg(to_jsonb(mo)||jsonb_build_object('priceDelta',trim_scale(mo."priceDelta")::text)-'modifierGroupId'-'createdAt'-'updatedAt' ORDER BY mo."sortOrder",mo.name) FROM modifier_options mo
 WHERE mo."modifierGroupId"=g.id AND (NOT menu_only OR mo.active AND mo.available)),'[]'::jsonb)) ORDER BY l."sortOrder",g.id)
 FROM product_modifier_groups l JOIN modifier_groups g ON g.id=l."modifierGroupId" WHERE l."productId"=p.id AND (NOT menu_only OR g.active)),'[]'::jsonb),
 'comboGroups',coalesce((SELECT jsonb_agg(to_jsonb(g)||jsonb_build_object('items',
 coalesce((SELECT jsonb_agg(to_jsonb(ci)-'comboGroupId'||jsonb_build_object('additionalPrice',trim_scale(ci."additionalPrice")::text) ORDER BY ci."sortOrder",ci.id) FROM combo_group_items ci
 WHERE ci."comboGroupId"=g.id AND (NOT menu_only OR ci.active)),'[]'::jsonb)) ORDER BY g."sortOrder",g.id) FROM combo_groups g WHERE g."comboProductId"=p.id),'[]'::jsonb)) ORDER BY p."sortOrder",p.name) AS items
 FROM products p CROSS JOIN (SELECT true AS menu_only) m WHERE p."categoryId"=cat.id AND p.active AND p.available
 AND (sqlc.narg(arg_featured)::boolean IS NULL OR p.featured=sqlc.narg(arg_featured)) AND (NULLIF(sqlc.arg(arg_area_id),'') IS NULL OR p."productionAreaId"=NULLIF(sqlc.arg(arg_area_id),'')::uuid)
 AND (sqlc.arg(arg_search)='' OR strpos(lower(p.name),lower(sqlc.arg(arg_search)))>0)) menu
 WHERE cat.active AND (NULLIF(sqlc.arg(arg_category_id),'') IS NULL OR cat.id=NULLIF(sqlc.arg(arg_category_id),'')::uuid) AND menu.items IS NOT NULL;

-- name: ReadVariant :one
SELECT (to_jsonb(v)||jsonb_build_object('price',trim_scale(v.price)::text))::jsonb AS payload FROM product_variants v WHERE v.id=sqlc.arg(arg_v)::text::uuid;

-- name: LockProduct :one
SELECT id::text FROM products WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: DeleteModifierAssignments :execresult
DELETE FROM product_modifier_groups WHERE "productId"=sqlc.arg(arg_id)::text::uuid;

-- name: LockComboBounds :one
SELECT "minSelections","maxSelections" FROM combo_groups WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: ReadComboGroup :one
SELECT (to_jsonb(g)||jsonb_build_object('items',
 coalesce((SELECT jsonb_agg(to_jsonb(ci)-'comboGroupId'||jsonb_build_object('additionalPrice',trim_scale(ci."additionalPrice")::text) ORDER BY ci."sortOrder",ci.id) FROM combo_group_items ci
 WHERE ci."comboGroupId"=g.id AND (NOT menu_only OR ci.active)),'[]'::jsonb)))::jsonb AS payload FROM combo_groups g CROSS JOIN (SELECT false AS menu_only) m WHERE g.id=sqlc.arg(arg_saved)::text::uuid;

-- name: ReadComboItemGroup :one
SELECT "comboGroupId"::text FROM combo_group_items WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: ReadComboItemProduct :one
SELECT p.name,g."comboProductId"::text FROM products p CROSS JOIN combo_groups g WHERE p.id=sqlc.arg(arg_product_id)::text::uuid AND g.id=sqlc.arg(arg_group_id)::text::uuid;

-- name: ReadComboItem :one
SELECT (to_jsonb(ci)-'comboGroupId'||jsonb_build_object('additionalPrice',trim_scale(ci."additionalPrice")::text))::jsonb AS payload FROM combo_group_items ci WHERE ci.id=sqlc.arg(arg_saved)::text::uuid;

-- name: LockModifierRules :one
SELECT "selectionType","minSelections","maxSelections",required FROM modifier_groups WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: DeleteModifierAssignment :execresult
DELETE FROM product_modifier_groups WHERE "productId"=sqlc.arg(arg_id)::text::uuid AND "modifierGroupId"=sqlc.arg(arg_group_id)::text::uuid;

-- name: DeleteComboItem :execresult
DELETE FROM combo_group_items WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: ReadModifierOption :one
SELECT (to_jsonb(mo)||jsonb_build_object('priceDelta',trim_scale(mo."priceDelta")::text))::jsonb AS payload FROM modifier_options mo WHERE mo.id=sqlc.arg(arg_saved)::text::uuid;

-- name: PromoteFirstProductImage :execresult
UPDATE product_images AS image SET "isPrimary"=true WHERE image.id=(SELECT candidate.id FROM product_images AS candidate WHERE candidate."productId"=sqlc.arg(arg_id)::text::uuid ORDER BY candidate."sortOrder",candidate.id LIMIT 1);

-- name: IsFirstProductImage :one
SELECT NOT EXISTS(SELECT 1 FROM product_images WHERE "productId"=sqlc.arg(arg_id)::text::uuid);

-- name: ClearPrimaryProductImage :execresult
UPDATE product_images SET "isPrimary"=false WHERE "productId"=sqlc.arg(arg_id)::text::uuid;

-- name: EnsureBusinessProfile :execresult
INSERT INTO businesses (id,name,"currencyCode")
VALUES (sqlc.arg(business_id)::text::uuid,sqlc.arg(business_name),sqlc.arg(currency_code)) ON CONFLICT (id) DO NOTHING;

-- name: InsertModifierAssignment :execresult
INSERT INTO product_modifier_groups ("productId","modifierGroupId","sortOrder")
VALUES (sqlc.arg(product_id)::text::uuid,sqlc.arg(group_id)::text::uuid,sqlc.arg(sort_order));
