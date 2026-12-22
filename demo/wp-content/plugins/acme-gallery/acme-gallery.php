<?php
/**
 * Plugin Name:       Acme Gallery
 * Plugin URI:        https://example.com/plugins/acme-gallery/
 * Description:       Image galleries in a responsive grid, with captions.
 * Version:           3.1.2
 * Requires at least: 6.0
 * Requires PHP:      7.4
 * Author:            Acme Plugins
 * Author URI:        https://example.com/
 * License:           GPL-2.0-or-later
 * Text Domain:       acme-gallery
 *
 * @package Acme_Gallery
 */

defined( 'ABSPATH' ) || exit;

require_once __DIR__ . '/includes/render.php';

add_shortcode( 'acme_gallery', 'acme_gallery_shortcode' );
