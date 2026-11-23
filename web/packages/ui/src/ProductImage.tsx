import { clsx } from 'clsx'
import {
  Archive, Baby, Backpack, BatteryCharging, Bath, Bed, BedSingle, Bike, Blinds, Bone, Box, Brush, CakeSlice, Camera, ChefHat, Coffee, CookingPot, Cylinder, Dog, Droplet,
  Droplets, Dumbbell, Fan, Fish, Flashlight, Flower2, Folder, Footprints, Gem, GlassWater, HardDrive, Hand, Headphones, Keyboard, Lamp, LampDesk, Laptop, Luggage, Microwave,
  Milk, MountainSnow, Mouse, Notebook, Package, Palette, PawPrint, PenTool, Plug, Printer, Puzzle, Sandwich, Scissors, Shirt, ShowerHead, Slice, Smartphone, Smile, Sofa,
  Sparkles, Speaker, SprayCan, Sprout, Tag, Tent, Umbrella, Usb, Utensils, Watch, Waves, Wind, Wrench,
  type LucideIcon,
} from 'lucide-react'
import { useState, type CSSProperties } from 'react'

/** 暂无实拍图的商品用 placeholder/{类型} 作为图片键，直接显示类型图形，不请求文件。 */
const PLACEHOLDER = 'placeholder/'

/** 商品图统一从共享静态目录读取：/products/{key}.webp */
export function productImageUrl(key: string) {
  return key.startsWith('http') || key.startsWith('/') ? key : `/products/${key}.webp`
}

/** 缺图时按商品类型显示线条图形与柔和底色，保持版面完整。 */
const FALLBACK: Record<string, [LucideIcon, number]> = {
  backpack: [Backpack, 220], bottle: [Milk, 200], charger: [Plug, 210], curtain: [Blinds, 35], cutlery: [Utensils, 25], 'desk-lamp': [LampDesk, 45],
  dock: [Usb, 215], 'drying-rack': [Shirt, 190], folder: [Folder, 40], 'food-bag': [Sandwich, 30], 'food-box': [Archive, 20], 'hair-dryer': [Wind, 330],
  headphones: [Headphones, 250], lantern: [Flashlight, 40], 'laptop-stand': [Laptop, 220], mouse: [Mouse, 230], mug: [Coffee, 25], 'neck-pillow': [BedSingle, 270],
  'packing-cube': [Box, 160], 'pet-carrier': [Dog, 30], 'pet-fountain': [PawPrint, 190], 'pour-over': [CookingPot, 30], 'power-bank': [BatteryCharging, 150],
  shaver: [Cylinder, 210], 'sleeping-bag': [MountainSnow, 170], 'storage-box': [Package, 40], suitcase: [Luggage, 230], towel: [Bath, 195],
  'travel-bottles': [Droplets, 185], 'trekking-pole': [MountainSnow, 140], umbrella: [Umbrella, 260], cup: [GlassWater, 200],
  speaker: [Speaker, 250], phone: [Smartphone, 215], keyboard: [Keyboard, 225], storage: [HardDrive, 210], camera: [Camera, 230], watch: [Watch, 240], fan: [Fan, 195],
  'luggage-tag': [Tag, 230], tent: [Tent, 140], 'camp-chair': [Sofa, 150], dumbbell: [Dumbbell, 10], bike: [Bike, 160], waves: [Waves, 200], fish: [Fish, 195],
  footprints: [Footprints, 20], bed: [Bed, 270], spray: [SprayCan, 185], lamp: [Lamp, 45], decor: [Flower2, 330], aroma: [Sparkles, 300], shower: [ShowerHead, 195],
  wrench: [Wrench, 30], sprout: [Sprout, 120], sofa: [Sofa, 35], 'cooking-pot': [CookingPot, 20], knife: [Slice, 15], microwave: [Microwave, 25], cake: [CakeSlice, 340],
  chef: [ChefHat, 30], skincare: [Droplet, 340], makeup: [Gem, 330], shampoo: [Bath, 190], 'body-care': [Hand, 25], smile: [Smile, 195], perfume: [Sparkles, 320],
  brush: [Brush, 300], nail: [Palette, 340], 'pet-food': [Bone, 30], 'pet-toy': [Puzzle, 40], 'pet-brush': [PawPrint, 30], baby: [Baby, 200], toy: [Puzzle, 45],
  notebook: [Notebook, 40], pen: [PenTool, 225], printer: [Printer, 220], palette: [Palette, 15], scissors: [Scissors, 230],
}

type ProductImageProps = { image: string; alt: string; className?: string; style?: CSSProperties; eager?: boolean }

export function ProductImage(props: ProductImageProps) {
  return <ProductImageContent key={props.image} {...props} />
}

function ProductImageContent({ image, alt, className, style, eager }: ProductImageProps) {
  const placeholder = image.startsWith(PLACEHOLDER)
  const [state, setState] = useState<'loading' | 'loaded' | 'failed'>(placeholder ? 'failed' : 'loading')
  const [Icon, hue] = FALLBACK[placeholder ? image.slice(PLACEHOLDER.length) : image] ?? [Package, 220]
  return (
    <div className={clsx('vc-media', className)} style={state === 'failed' ? { ...style, '--vc-media-hue': hue } as CSSProperties : style}>
      {state !== 'failed' && (
        <img
          src={productImageUrl(image)}
          alt={alt}
          loading={eager ? 'eager' : 'lazy'}
          decoding="async"
          data-loaded={state === 'loaded'}
          onLoad={() => setState('loaded')}
          onError={() => setState('failed')}
        />
      )}
      {state === 'failed' && (
        <div className="vc-media__fallback" role={alt ? 'img' : undefined} aria-label={alt || undefined} aria-hidden={!alt}>
          <Icon />
        </div>
      )}
    </div>
  )
}
